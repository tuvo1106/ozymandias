package tracestore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/cockroachdb/pebble"

	"github.com/tuvo1106/ozymandias/pkg/wire"
)

// claim is one call's reservation of an entry key. ok is written before done is closed, so a
// waiter that has received from done may read it.
type claim struct {
	done chan struct{}
	ok   bool
}

// appendOp is one Append in progress.
type appendOp struct {
	s     *Store
	b     *pebble.Batch
	spans []wire.Span

	byID      map[string]*wire.Span // by trace id and span id
	traceErr  map[string]bool       // traces with an error in this batch
	firstHour map[string]uint32

	own      map[string]*claim // entry keys this call reserved in s.inflight
	deferred []*claim          // other calls' reservations this call saw and skipped past
	newKnown []string
	edges    []edgeDelta
	parked   []parkedEdge
	taken    []parkedEdge // removed from the waiting children
}

func (s *Store) append(ctx context.Context, spans []wire.Span) error {
	s.sweepMu.RLock()
	defer s.sweepMu.RUnlock()

	b := s.db.NewBatch()
	defer func() { _ = s.db.CloseBatch(b) }()
	op := appendOp{
		s: s, b: b, spans: spans,
		byID:      make(map[string]*wire.Span, len(spans)),
		firstHour: map[string]uint32{},
		own:       map[string]*claim{},
	}
	defer op.release(false)
	op.scan()

	err := op.stage()
	if err == nil {
		err = op.commit()
	}
	if err != nil {
		// The agent resends the batch, and these children must still be waiting when it does.
		s.park(op.taken)
		return err
	}
	op.release(true) // before waiting: two calls each waiting on the other's keys would otherwise deadlock
	s.addKnown(op.newKnown)
	s.park(op.parked)
	s.spansAppended.Add(int64(len(spans)))
	s.edgesRecorded.Add(int64(len(op.edges)))
	// After this call's own writes are booked: a failed claimant must not cost them.
	return op.awaitDeferred(ctx)
}

func (op *appendOp) scan() {
	for i := range op.spans {
		sp := &op.spans[i]
		op.byID[sp.TraceID+sp.SpanID] = sp
		if sp.Error == 1 {
			if op.traceErr == nil {
				op.traceErr = map[string]bool{}
			}
			op.traceErr[sp.TraceID] = true
		}
		if h := hourOf(sp.Start); op.firstHour[sp.TraceID] == 0 || h < op.firstHour[sp.TraceID] {
			op.firstHour[sp.TraceID] = h
		}
	}
}

func (op *appendOp) stage() error {
	for i := range op.spans {
		if err := op.stageSpan(&op.spans[i]); err != nil {
			return err
		}
	}
	for tid, h := range op.firstHour {
		trace, _ := decodeID(tid, traceLen)
		if err := op.b.Set(seenKey(h, trace), nil, nil); err != nil {
			return err
		}
	}
	op.adoptWaiting()
	return writeEdges(op.b, op.edges)
}

func (op *appendOp) stageSpan(sp *wire.Span) error {
	trace, _ := decodeID(sp.TraceID, traceLen)
	span, _ := decodeID(sp.SpanID, spanLen)
	if trace == nil || span == nil {
		return nil // the wire decoder never lets this through; a direct caller might
	}
	raw, err := json.Marshal(sp)
	if err != nil {
		return fmt.Errorf("tracestore: encoding span: %w", err)
	}
	if err := op.b.Set(spanKey(trace, span), op.s.enc.EncodeAll(raw, nil), nil); err != nil {
		return err
	}
	if !sp.TopLevel() {
		return nil
	}
	isNew, err := op.stageEntry(sp, trace, span)
	if err != nil {
		return err
	}
	if isNew && sp.ParentID != "" {
		op.linkToParent(sp, trace)
	}
	return nil
}

// stageEntry writes a top-level span's index keys. isNew is false for a call that is already
// indexed, or that a concurrent Append is indexing: its edge must not be counted again.
func (op *appendOp) stageEntry(sp *wire.Span, trace, span []byte) (isNew bool, err error) {
	env := sp.Meta["env"]
	sum := Summary{Name: sp.Name, Resource: wire.Truncate(sp.Resource, summaryResource), Duration: sp.Duration, Error: sp.Error}
	if op.traceErr[sp.TraceID] {
		sum.TraceError = 1
	}
	fmt.Sscanf(sp.Meta["http.status_code"], "%d", &sum.StatusCode) //nolint:errcheck // absent or malformed leaves 0

	// Reserve, then look: otherwise a concurrent resend could count the call again.
	key := entryKey(env, sp.Service, sp.Start, trace, span)
	if op.reserve(string(key)) {
		isNew = !op.s.exists(key)
		val, _ := json.Marshal(sum)
		if err := op.b.Set(key, val, nil); err != nil {
			return false, err
		}
	}
	if err := op.b.Set(resourceKey(env, sp.Service, sum.Resource, sp.Start, trace, span), nil, nil); err != nil {
		return false, err
	}
	if op.traceErr[sp.TraceID] {
		if err := op.b.Set(errorKey(env, sp.Service, sp.Start, trace, span), nil, nil); err != nil {
			return false, err
		}
	}
	if err := op.stageService(string(serviceKey(env, sp.Service))); err != nil {
		return false, err
	}
	if isNew {
		op.s.entriesIndexed.Inc()
	}
	return isNew, nil
}

// reserve claims an entry key for this call. Only the claimant writes the key; another call that
// has it waits for the claimant, and fails if the claimant did.
func (op *appendOp) reserve(key string) bool {
	s := op.s
	s.mu.Lock()
	c, taken := s.inflight[key]
	if !taken {
		c = &claim{done: make(chan struct{})}
		s.inflight[key] = c
		op.own[key] = c
	}
	s.mu.Unlock()
	if !taken {
		if s.afterReserve != nil {
			s.afterReserve()
		}
		return true
	}
	if len(op.deferred) == 0 || op.deferred[len(op.deferred)-1] != c {
		op.deferred = append(op.deferred, c)
		if s.afterDefer != nil {
			s.afterDefer()
		}
	}
	return false
}

// release tells the calls waiting on this one's reservations whether it committed. Only the first
// release does anything.
func (op *appendOp) release(committed bool) {
	op.s.mu.Lock()
	defer op.s.mu.Unlock()
	for k, c := range op.own {
		c.ok = committed
		close(c.done)
		delete(op.s.inflight, k)
	}
	op.own = nil
}

func (op *appendOp) awaitDeferred(ctx context.Context) error {
	for _, c := range op.deferred {
		select {
		case <-c.done:
		case <-ctx.Done():
			return ctx.Err()
		}
		if !c.ok {
			return errors.New("tracestore: a concurrent resend of this batch failed to commit; resend")
		}
	}
	return nil
}

func (op *appendOp) stageService(key string) error {
	op.s.mu.Lock()
	_, seen := op.s.known[key]
	op.s.mu.Unlock()
	if seen {
		return nil
	}
	op.newKnown = append(op.newKnown, key)
	return op.b.Set([]byte(key), nil, nil)
}

func (s *Store) addKnown(keys []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, k := range keys {
		s.known[k] = struct{}{}
	}
}

func (op *appendOp) linkToParent(sp *wire.Span, trace []byte) {
	d := edgeDelta{env: sp.Meta["env"], child: sp.Service, hour: hourOf(sp.Start), err: sp.Error == 1, dur: sp.Duration}
	if p, ok := op.byID[sp.TraceID+sp.ParentID]; ok {
		d.parent = p.Service
	} else if service, ok := op.s.parentService(trace, sp.ParentID); ok {
		d.parent = service
	} else {
		op.parked = append(op.parked, parkedEdge{key: sp.TraceID + sp.ParentID, edge: d})
		return
	}
	op.edges = append(op.edges, d)
}

func (op *appendOp) adoptWaiting() {
	for i := range op.spans {
		key := op.spans[i].TraceID + op.spans[i].SpanID
		for _, d := range op.s.takePending(key) {
			op.taken = append(op.taken, parkedEdge{key: key, edge: d})
			d.parent = op.spans[i].Service
			op.edges = append(op.edges, d)
		}
	}
}

func (op *appendOp) commit() error {
	s := op.s
	if s.failCommit != nil {
		if err := s.failCommit(); err != nil {
			return fmt.Errorf("tracestore: committing: %w", err)
		}
	}
	if err := s.db.Write(func() error { return op.b.Commit(s.appendOpts()) }); err != nil {
		return fmt.Errorf("tracestore: committing: %w", err)
	}
	return nil
}
