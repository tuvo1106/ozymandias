package intake

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tuvo1106/ozymandias/internal/queue"
	"github.com/tuvo1106/ozymandias/internal/selfmetrics"
)

// Consumer pacing. A batch is the unit of commit: one offset-file fsync per batch, so a bigger
// batch amortizes the fsync and a smaller one bounds how much is redelivered after a crash.
// The stores absorb a redelivery, so the batch is sized for throughput.
const (
	consumeBatch   = 64
	retryMin       = 100 * time.Millisecond
	retryMax       = 5 * time.Second
	consumerPrefix = "store"
)

// Syncer is a store that can leave its fsync out of Append: Append returns once the data is
// written, and Sync makes everything appended before the call durable. The consumer syncs once
// per batch instead of once per record.
type Syncer interface{ Sync() error }

// ConsumerName is the queue consumer name for a topic's store.
func ConsumerName(topic string) string { return consumerPrefix + "-" + topic }

// RunConsumer drains one topic into its store until ctx ends: poll, apply, sync the stores that
// deferred their fsync, commit. Any other order loses data in a crash; this one repeats a batch,
// which the stores absorb, within the limit on [Intake.Apply].
//
// After a failed Sync the whole batch is applied again: the kernel may have dropped the pages, and
// a second fsync would succeed without them.
//
// A store's error is retried and never skipped, so the topic backs up and intake sheds load. Only a
// record that does not decode is counted and passed over (errPoison).
//
// pending is the produce time of the batch's first record, for ozy.queue.lag_seconds.
func (in *Intake) RunConsumer(ctx context.Context, topic string, c *queue.Consumer, pending *atomic.Int64) error {
	poisoned := in.opts.Metrics.Counter("ozy.consumer.poison_records", "topic:"+topic)
	failures := in.opts.Metrics.Counter("ozy.consumer.queue_errors", "topic:"+topic)
	// A counter that can never move would read as health.
	syncers := in.opts.CommitSync[topic]
	var syncs, syncFailures *selfmetrics.Counter
	if len(syncers) > 0 {
		syncs = in.opts.Metrics.Counter("ozy.consumer.syncs", "topic:"+topic)
		syncFailures = in.opts.Metrics.Counter("ozy.consumer.sync_errors", "topic:"+topic)
	}
	// Giving up would leave intake answering 202 for a store that nobody feeds.
	delay := retryMin
	pause := func(op string, err error, count *selfmetrics.Counter) bool {
		count.Add(1)
		in.opts.Logger.Warn("consumer: "+op+" failed; retrying", "topic", topic, "err", err, "after", delay)
		t := in.opts.Clock.NewTimer(delay)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return false
		case <-t.C():
		}
		delay = min(delay*2, retryMax)
		return true
	}
	for {
		recs, err := c.Poll(ctx, consumeBatch)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, queue.ErrClosed) {
				return nil
			}
			if !pause("queue poll", err, failures) {
				return nil
			}
			continue
		}
		delay = retryMin
		pending.Store(recs[0].Time.UnixNano())
		for {
			skipped, ok := in.applyBatch(ctx, topic, recs)
			if !ok {
				return nil // ctx ended mid-retry: nothing of this batch is committed
			}
			if len(syncers) == 0 {
				poisoned.Add(skipped)
				break
			}
			err := syncAll(syncers)
			if err == nil {
				syncs.Add(1)
				poisoned.Add(skipped)
				break
			}
			if !pause("store sync", err, syncFailures) {
				return nil
			}
		}
		for {
			err := c.Commit(recs[len(recs)-1].Offset)
			if err == nil {
				break
			}
			if errors.Is(err, queue.ErrClosed) || ctx.Err() != nil {
				return nil
			}
			if !pause("queue commit", err, failures) {
				return nil
			}
		}
		delay = retryMin
	}
}

// applyBatch applies a polled batch record by record. It returns how many records were
// poison (counted by the caller once the batch is committed to, so a re-applied batch does not
// count them twice), and false if ctx ended before the batch was applied.
func (in *Intake) applyBatch(ctx context.Context, topic string, recs []queue.Record) (poison int64, ok bool) {
	for _, rec := range recs {
		if err := in.applyWithRetry(ctx, topic, rec.Payload); err != nil {
			if errors.Is(err, errPoison) {
				poison++
				in.opts.Logger.Error("consumer: skipping an undecodable record",
					"topic", topic, "offset", rec.Offset, "err", err)
				continue
			}
			return poison, false
		}
	}
	return poison, true
}

// syncAll syncs every store of a topic at once, and all of them even when one fails, so a store
// that can flush is not left unflushed behind one that cannot. The stores are independent files, so
// a topic that writes two (sketches) pays one fsync's latency, not two.
func syncAll(syncers []Syncer) error {
	if len(syncers) == 1 {
		return syncers[0].Sync()
	}
	errs := make([]error, len(syncers))
	var wg sync.WaitGroup
	for i, s := range syncers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = s.Sync()
		}()
	}
	wg.Wait()
	return errors.Join(errs...)
}

// applyWithRetry retries a store failure until it succeeds or ctx ends. A nil result means applied;
// errPoison is returned as is; any other non-nil error means ctx ended.
func (in *Intake) applyWithRetry(ctx context.Context, topic string, payload []byte) error {
	delay := retryMin
	for {
		err := in.Apply(ctx, topic, payload)
		if err == nil || errors.Is(err, errPoison) {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		in.opts.Logger.Warn("consumer: store failed; retrying", "topic", topic, "err", err, "after", delay)
		t := in.opts.Clock.NewTimer(delay)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C():
		}
		delay = min(delay*2, retryMax)
	}
}
