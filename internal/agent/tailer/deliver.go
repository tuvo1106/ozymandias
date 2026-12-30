package tailer

import (
	"context"
	"fmt"
	"regexp"
	"time"

	"github.com/tuvo1106/ozymandias/internal/agent/logpipeline"
	"github.com/tuvo1106/ozymandias/pkg/wire"
)

// Sink receives batches of logs and returns nil only once they are durably accepted downstream (the
// intake answered 2xx). The tailer commits a file's offset only after Send returns nil: that
// ordering is the whole of its at-least-once guarantee.
type Sink interface {
	Send(ctx context.Context, logs []wire.Log) error
}

// DefaultBatchLogs is how many logs one Send carries at most; it is the wire's per-request limit.
const DefaultBatchLogs = wire.MaxLogsPerRequest

// stream is what one tailed thing (a file, a container) feeds: the
// multiline joiner, the pipeline, and the sink, in that order.
type stream struct {
	ml    *multiline
	pl    *logpipeline.Pipeline
	meta  logpipeline.Meta
	sink  Sink
	batch int
}

func newStream(pl *logpipeline.Pipeline, meta logpipeline.Meta, start *regexp.Regexp, sink Sink, batch int) *stream {
	if batch <= 0 || batch > wire.MaxLogsPerRequest {
		batch = DefaultBatchLogs
	}
	return &stream{ml: newMultiline(start), pl: pl, meta: meta, sink: sink, batch: batch}
}

// maxBatchRawBytes bounds a batch by its raw bytes too: ozyd answers a body over its limit with a
// 413, and the whole batch would be dropped. An eighth of the limit leaves room for JSON.
const maxBatchRawBytes = wire.MaxDecompressedBytes / 8

// deliver pushes events through the pipeline and the sink in batches, and returns the end of
// the last event accepted: the offset that may be committed. Events that turn into no logs
// count as delivered, so a Rails request still open in the pipeline is lost in a crash.
//
// commit, if set, runs after every accepted batch, which bounds the repeat after a crash to one.
func (s *stream) deliver(ctx context.Context, events []event, committed int64, now time.Time, commit func(end int64)) (int64, error) {
	var logs []wire.Log
	rawBytes := 0
	lastEnd := committed
	flush := func(end int64) error {
		if len(logs) > 0 {
			if err := s.sink.Send(ctx, logs); err != nil {
				return fmt.Errorf("sending %d logs: %w", len(logs), err)
			}
			logs = logs[:0]
		}
		rawBytes = 0
		lastEnd = end
		if commit != nil {
			commit(end)
		}
		return nil
	}
	for _, e := range events {
		m := s.meta
		m.Received = now
		m.Stderr = e.stderr
		out := s.pl.Process(e.text, m)
		logs = append(logs, out...)
		if len(out) > 0 {
			rawBytes += len(e.text)
		}
		if len(logs) >= s.batch || rawBytes >= maxBatchRawBytes {
			if err := flush(e.end); err != nil {
				return lastEnd, err
			}
		}
	}
	if len(events) > 0 {
		if err := flush(events[len(events)-1].end); err != nil {
			return lastEnd, err
		}
	}
	return lastEnd, nil
}
