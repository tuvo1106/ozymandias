package otlp

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
)

// Limits on one request, whatever its size in bytes. An SDK sends 512 records at
// a time by default and an OpenTelemetry Collector 8192.
const (
	maxRecords = 20_000
	// maxValues counts attributes, list elements and span events.
	maxValues = 500_000
	// maxDepth bounds how deep an attribute value may nest.
	maxDepth = 16
)

// errTooLarge is a request over maxRecords or maxValues. It is an answer of 413:
// the sender must split the batch, not send it again.
var errTooLarge = errors.New("request holds too much")

// attr is one attribute. Value is nil, string, bool, int64, float64, []any or
// map[string]any, the last two holding the same types.
type attr struct {
	key   string
	value any
}

// batch is the records of one resource (one process, in practice).
type batch[T any] struct {
	resource []attr
	records  []T
}

// scope is the instrumentation scope: which library, or part of the app, made the
// records.
type scope struct {
	name, version string
	attrs         []attr
	key           string // see id
}

// id tells scopes apart: two may use one metric name. It is a hash made once, since
// every point of the scope carries it and the attributes can be megabytes.
func (s *scope) id() string {
	if s.key == "" {
		sum := sha256.Sum256(fmt.Appendf(nil, "%q %q %s", s.name, s.version, streamKey(s.attrs)))
		s.key = string(sum[:])
	}
	return s.key
}

// span is an OTLP span with its ids in hex.
type span struct {
	traceID, spanID, parentID string
	state                     string // W3C tracestate
	name                      string
	kind                      int
	start, end                uint64 // unix nanoseconds
	flags                     uint32
	attrs                     []attr
	events                    []event
	failed                    bool
	statusMessage             string
}

type event struct {
	name  string
	attrs []attr
}

// OTLP's SpanKind. 0 is unspecified.
const (
	kindInternal = 1 + iota
	kindServer
	kindClient
	kindProducer
	kindConsumer
)

// statusError is OTLP's Status.code for a failed span.
const statusError = 2

// Span.flags: whether the parent's context came from another process, and
// whether the sender knows. Older SDKs set neither.
const (
	flagHasIsRemote = 0x100
	flagIsRemote    = 0x200
)

type logRecord struct {
	time, observed  uint64 // unix nanoseconds
	severity        int
	severityText    string
	body            any
	event           string
	attrs           []attr
	traceID, spanID string
	logger          string // the instrumentation scope
}

// budget counts what a request makes the decoder build.
type budget struct{ records, values int }

func (b *budget) record() error {
	if b.records++; b.records > maxRecords {
		return fmt.Errorf("%w: more than %d records; send smaller batches", errTooLarge, maxRecords)
	}
	return nil
}

func (b *budget) value() error {
	if b.values++; b.values > maxValues {
		return fmt.Errorf("%w: more than %d attribute values; send smaller batches", errTooLarge, maxValues)
	}
	return nil
}

// tooDeep replaces a value nested past maxDepth.
const tooDeep = "[nested too deeply]"

// number makes a double safe to encode as JSON, which has no NaN or infinity.
func number(f float64) any {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return fmt.Sprint(f)
	}
	return f
}
