package otlp

import (
	"encoding/base64"
	"encoding/hex"
	"math"
	"strings"

	"github.com/tuvo1106/ozymandias/internal/protowire"
)

// Keys are field<<3 | wire type, from opentelemetry-proto v1. The tests check them
// against the official schema (testdata/golden/otlp.binpb).
const (
	// Export{Trace,Logs,Metrics}ServiceRequest: resource_spans, resource_logs, resource_metrics.
	keyResourceBatches = 1<<3 | protowire.Bytes
	// ResourceSpans, ResourceLogs, ResourceMetrics.
	keyResource     = 1<<3 | protowire.Bytes
	keyScopeBatches = 2<<3 | protowire.Bytes
	// ScopeSpans, ScopeLogs, ScopeMetrics.
	keyScope   = 1<<3 | protowire.Bytes
	keyRecords = 2<<3 | protowire.Bytes

	keyResourceAttrs = 1<<3 | protowire.Bytes
	keyScopeName     = 1<<3 | protowire.Bytes
	keyScopeVersion  = 2<<3 | protowire.Bytes
	keyScopeAttrs    = 3<<3 | protowire.Bytes

	keySpanTraceID  = 1<<3 | protowire.Bytes
	keySpanID       = 2<<3 | protowire.Bytes
	keySpanState    = 3<<3 | protowire.Bytes
	keySpanParentID = 4<<3 | protowire.Bytes
	keySpanName     = 5<<3 | protowire.Bytes
	keySpanKind     = 6<<3 | protowire.Varint
	keySpanStart    = 7<<3 | protowire.Fixed64
	keySpanEnd      = 8<<3 | protowire.Fixed64
	keySpanAttrs    = 9<<3 | protowire.Bytes
	keySpanEvents   = 11<<3 | protowire.Bytes
	keySpanStatus   = 15<<3 | protowire.Bytes
	keySpanFlags    = 16<<3 | protowire.Fixed32

	keyEventName  = 2<<3 | protowire.Bytes
	keyEventAttrs = 3<<3 | protowire.Bytes

	keyStatusMessage = 2<<3 | protowire.Bytes
	keyStatusCode    = 3<<3 | protowire.Varint

	keyLogTime         = 1<<3 | protowire.Fixed64
	keyLogSeverity     = 2<<3 | protowire.Varint
	keyLogSeverityText = 3<<3 | protowire.Bytes
	keyLogBody         = 5<<3 | protowire.Bytes
	keyLogAttrs        = 6<<3 | protowire.Bytes
	keyLogTraceID      = 9<<3 | protowire.Bytes
	keyLogSpanID       = 10<<3 | protowire.Bytes
	keyLogObserved     = 11<<3 | protowire.Fixed64
	keyLogEvent        = 12<<3 | protowire.Bytes

	keyAttrKey   = 1<<3 | protowire.Bytes
	keyAttrValue = 2<<3 | protowire.Bytes

	keyValueString = 1<<3 | protowire.Bytes
	keyValueBool   = 2<<3 | protowire.Varint
	keyValueInt    = 3<<3 | protowire.Varint
	keyValueDouble = 4<<3 | protowire.Fixed64
	keyValueArray  = 5<<3 | protowire.Bytes
	keyValueMap    = 6<<3 | protowire.Bytes
	keyValueBytes  = 7<<3 | protowire.Bytes
	// ArrayValue.values and KeyValueList.values.
	keyElements = 1<<3 | protowire.Bytes
)

func protoTraces(body []byte) ([]batch[span], error) {
	return protoBatches(body, func(b []byte, _ *scope, out []span, n *budget) ([]span, error) {
		if err := n.record(); err != nil {
			return nil, err
		}
		s, err := protoSpan(b, n)
		return append(out, s), err
	})
}

func protoLogs(body []byte) ([]batch[logRecord], error) {
	return protoBatches(body, func(b []byte, from *scope, out []logRecord, n *budget) ([]logRecord, error) {
		if err := n.record(); err != nil {
			return nil, err
		}
		r, err := protoLog(b, from.name, n)
		return append(out, r), err
	})
}

// appendRecords decodes one entry of a scope's list and appends what it holds: a span,
// a log, or all the points of a metric.
type appendRecords[T any] func(b []byte, from *scope, out []T, n *budget) ([]T, error)

// protoBatches walks the three levels the requests share: request, resource,
// scope. A resource may follow its records on the wire, so a batch is complete
// only when its message ends.
func protoBatches[T any](body []byte, decode appendRecords[T]) ([]batch[T], error) {
	var out []batch[T]
	n := &budget{}
	for f, err := range protowire.Fields(body) {
		if err != nil {
			return nil, err
		}
		if f.Key != keyResourceBatches {
			continue
		}
		var b batch[T]
		for f, err := range protowire.Fields(f.Bytes) {
			if err != nil {
				return nil, err
			}
			switch f.Key {
			case keyResource:
				if b.resource, err = protoAttrs(f.Bytes, keyResourceAttrs, b.resource, n); err != nil {
					return nil, err
				}
			case keyScopeBatches:
				if b.records, err = protoScope(f.Bytes, b.records, decode, n); err != nil {
					return nil, err
				}
			}
		}
		if len(b.records) > 0 {
			out = append(out, b)
		}
	}
	return out, nil
}

func protoScope[T any](msg []byte, out []T, decode appendRecords[T], n *budget) ([]T, error) {
	var from scope
	for f, err := range protowire.Fields(msg) {
		if err != nil {
			return nil, err
		}
		if f.Key != keyScope {
			continue
		}
		for g, err := range protowire.Fields(f.Bytes) {
			if err != nil {
				return nil, err
			}
			switch g.Key {
			case keyScopeName:
				from.name = text(g.Bytes)
			case keyScopeVersion:
				from.version = text(g.Bytes)
			}
		}
		if from.attrs, err = protoAttrs(f.Bytes, keyScopeAttrs, from.attrs, n); err != nil {
			return nil, err
		}
	}
	for f := range protowire.Fields(msg) {
		if f.Key != keyRecords {
			continue
		}
		var err error
		if out, err = decode(f.Bytes, &from, out, n); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func protoSpan(msg []byte, n *budget) (span, error) {
	var s span
	for f, err := range protowire.Fields(msg) {
		if err != nil {
			return s, err
		}
		switch f.Key {
		case keySpanTraceID:
			s.traceID = hex.EncodeToString(f.Bytes)
		case keySpanID:
			s.spanID = hex.EncodeToString(f.Bytes)
		case keySpanParentID:
			s.parentID = hex.EncodeToString(f.Bytes)
		case keySpanState:
			s.state = text(f.Bytes)
		case keySpanName:
			s.name = text(f.Bytes)
		case keySpanKind:
			s.kind = int(int32(f.Uint))
		case keySpanStart:
			s.start = f.Uint
		case keySpanEnd:
			s.end = f.Uint
		case keySpanFlags:
			s.flags = uint32(f.Uint)
		case keySpanAttrs:
			s.attrs, err = protoAttr(f.Bytes, s.attrs, 0, n)
		case keySpanEvents:
			err = protoEvent(f.Bytes, &s, n)
		case keySpanStatus:
			err = protoStatus(f.Bytes, &s)
		}
		if err != nil {
			return s, err
		}
	}
	return s, nil
}

func protoEvent(msg []byte, s *span, n *budget) error {
	if err := n.value(); err != nil {
		return err
	}
	var e event
	for f, err := range protowire.Fields(msg) {
		if err != nil {
			return err
		}
		switch f.Key {
		case keyEventName:
			e.name = text(f.Bytes)
		case keyEventAttrs:
			if e.attrs, err = protoAttr(f.Bytes, e.attrs, 0, n); err != nil {
				return err
			}
		}
	}
	s.events = append(s.events, e)
	return nil
}

func protoStatus(msg []byte, s *span) error {
	for f, err := range protowire.Fields(msg) {
		if err != nil {
			return err
		}
		switch f.Key {
		case keyStatusMessage:
			s.statusMessage = text(f.Bytes)
		case keyStatusCode:
			s.failed = f.Uint == statusError
		}
	}
	return nil
}

func protoLog(msg []byte, scope string, n *budget) (logRecord, error) {
	r := logRecord{logger: scope}
	for f, err := range protowire.Fields(msg) {
		if err != nil {
			return r, err
		}
		switch f.Key {
		case keyLogTime:
			r.time = f.Uint
		case keyLogObserved:
			r.observed = f.Uint
		case keyLogSeverity:
			r.severity = int(int32(f.Uint))
		case keyLogSeverityText:
			r.severityText = text(f.Bytes)
		case keyLogBody:
			r.body, err = protoValue(f.Bytes, 0, n)
		case keyLogAttrs:
			r.attrs, err = protoAttr(f.Bytes, r.attrs, 0, n)
		case keyLogTraceID:
			r.traceID = hex.EncodeToString(f.Bytes)
		case keyLogSpanID:
			r.spanID = hex.EncodeToString(f.Bytes)
		case keyLogEvent:
			r.event = text(f.Bytes)
		}
		if err != nil {
			return r, err
		}
	}
	return r, nil
}

// protoAttrs appends every KeyValue that msg holds under key.
func protoAttrs(msg []byte, key uint64, out []attr, n *budget) ([]attr, error) {
	for f, err := range protowire.Fields(msg) {
		if err != nil {
			return nil, err
		}
		if f.Key != key {
			continue
		}
		if out, err = protoAttr(f.Bytes, out, 0, n); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func protoAttr(msg []byte, out []attr, depth int, n *budget) ([]attr, error) {
	if err := n.value(); err != nil {
		return nil, err
	}
	var a attr
	for f, err := range protowire.Fields(msg) {
		if err != nil {
			return nil, err
		}
		switch f.Key {
		case keyAttrKey:
			a.key = text(f.Bytes)
		case keyAttrValue:
			if a.value, err = protoValue(f.Bytes, depth, n); err != nil {
				return nil, err
			}
		}
	}
	return append(out, a), nil
}

// protoValue decodes an AnyValue: a oneof, so the last field present wins.
func protoValue(msg []byte, depth int, n *budget) (any, error) {
	if depth >= maxDepth {
		return tooDeep, nil
	}
	var v any
	for f, err := range protowire.Fields(msg) {
		if err != nil {
			return nil, err
		}
		switch f.Key {
		case keyValueString:
			v = text(f.Bytes)
		case keyValueBool:
			v = f.Uint != 0
		case keyValueInt:
			v = int64(f.Uint)
		case keyValueDouble:
			v = number(math.Float64frombits(f.Uint))
		case keyValueBytes:
			v = base64.StdEncoding.EncodeToString(f.Bytes)
		case keyValueArray:
			list := []any{}
			for f, err := range protowire.Fields(f.Bytes) {
				if err != nil {
					return nil, err
				}
				if f.Key != keyElements {
					continue
				}
				if err := n.value(); err != nil {
					return nil, err
				}
				e, err := protoValue(f.Bytes, depth+1, n)
				if err != nil {
					return nil, err
				}
				list = append(list, e)
			}
			v = list
		case keyValueMap:
			var attrs []attr
			for f, err := range protowire.Fields(f.Bytes) {
				if err != nil {
					return nil, err
				}
				if f.Key != keyElements {
					continue
				}
				if attrs, err = protoAttr(f.Bytes, attrs, depth+1, n); err != nil {
					return nil, err
				}
			}
			v = object(attrs)
		}
	}
	return v, nil
}

// object is attrs as a JSON object. The last of a repeated key wins.
func object(attrs []attr) map[string]any {
	m := make(map[string]any, len(attrs))
	for _, a := range attrs {
		m[a.key] = a.value
	}
	return m
}

// text copies a string field. proto3 strings must be UTF-8 and the official
// library refuses the whole request otherwise; one bad byte in a log line is not
// a reason to lose the batch, so it is replaced.
func text(b []byte) string { return strings.ToValidUTF8(string(b), "\uFFFD") }
