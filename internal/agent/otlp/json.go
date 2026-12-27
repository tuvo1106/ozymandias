package otlp

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// OTLP/JSON is protobuf's JSON mapping with two exceptions that a stock protobuf
// library gets wrong: ids are hex, not base64, and enums are numbers. 64-bit
// integers may be strings, because JavaScript cannot hold them.

// maxJSONNodes bounds the commas and brackets outside strings, which bounds what
// encoding/json can allocate. An attribute costs four of them.
const maxJSONNodes = 4 * maxValues

type jsonResource struct {
	Attributes []jsonAttr `json:"attributes"`
}

type jsonScope struct {
	Name string `json:"name"`
}

type jsonAttr struct {
	Key   string    `json:"key"`
	Value jsonValue `json:"value"`
}

type jsonValue struct {
	String *string    `json:"stringValue"`
	Bool   *bool      `json:"boolValue"`
	Int    *jsonInt   `json:"intValue"`
	Double *jsonFloat `json:"doubleValue"`
	Bytes  *string    `json:"bytesValue"`
	Array  *struct {
		Values []jsonValue `json:"values"`
	} `json:"arrayValue"`
	Map *struct {
		Values []jsonAttr `json:"values"`
	} `json:"kvlistValue"`
}

type jsonSpan struct {
	TraceID      string     `json:"traceId"`
	SpanID       string     `json:"spanId"`
	ParentSpanID string     `json:"parentSpanId"`
	State        string     `json:"traceState"`
	Name         string     `json:"name"`
	Kind         int        `json:"kind"`
	Start        jsonNanos  `json:"startTimeUnixNano"`
	End          jsonNanos  `json:"endTimeUnixNano"`
	Flags        uint32     `json:"flags"`
	Attributes   []jsonAttr `json:"attributes"`
	Events       []struct {
		Name       string     `json:"name"`
		Attributes []jsonAttr `json:"attributes"`
	} `json:"events"`
	Status struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"status"`
}

type jsonLog struct {
	Time         jsonNanos  `json:"timeUnixNano"`
	Observed     jsonNanos  `json:"observedTimeUnixNano"`
	Severity     int        `json:"severityNumber"`
	SeverityText string     `json:"severityText"`
	Body         jsonValue  `json:"body"`
	Event        string     `json:"eventName"`
	Attributes   []jsonAttr `json:"attributes"`
	TraceID      string     `json:"traceId"`
	SpanID       string     `json:"spanId"`
}

// jsonNanos is a fixed64, as a string or a number. A null never reaches these
// methods' parsers: protobuf's JSON mapping reads it as "not set".
type jsonNanos uint64

func (n *jsonNanos) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		return nil
	}
	v, err := strconv.ParseUint(unquote(b), 10, 64)
	*n = jsonNanos(v)
	return err
}

// jsonInt is an int64, as a string or a number.
type jsonInt int64

func (n *jsonInt) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		return nil
	}
	v, err := strconv.ParseInt(unquote(b), 10, 64)
	*n = jsonInt(v)
	return err
}

// jsonFloat is a double: a number, or the strings "NaN", "Infinity" and "-Infinity".
type jsonFloat float64

func (n *jsonFloat) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		return nil
	}
	v, err := strconv.ParseFloat(unquote(b), 64)
	*n = jsonFloat(v)
	return err
}

func unquote(b []byte) string { return strings.Trim(string(b), `"`) }

func jsonTraces(body []byte) ([]batch[span], int, error) {
	var req struct {
		ResourceSpans []struct {
			Resource   jsonResource `json:"resource"`
			ScopeSpans []struct {
				Spans []json.RawMessage `json:"spans"`
			} `json:"scopeSpans"`
		} `json:"resourceSpans"`
	}
	if err := unmarshal(body, &req); err != nil {
		return nil, 0, err
	}
	var out []batch[span]
	n, bad := &budget{}, 0
	for _, rs := range req.ResourceSpans {
		b := batch[span]{resource: jsonAttrs(rs.Resource.Attributes, 0)}
		for _, ss := range rs.ScopeSpans {
			for _, raw := range ss.Spans {
				if err := n.record(); err != nil {
					return nil, 0, err
				}
				var j jsonSpan
				if json.Unmarshal(raw, &j) != nil {
					bad++
					continue
				}
				s := span{
					traceID: strings.ToLower(j.TraceID), spanID: strings.ToLower(j.SpanID), parentID: strings.ToLower(j.ParentSpanID),
					state: j.State, name: j.Name, kind: j.Kind, start: uint64(j.Start), end: uint64(j.End), flags: j.Flags,
					attrs: jsonAttrs(j.Attributes, 0), failed: j.Status.Code == statusError, statusMessage: j.Status.Message,
				}
				for _, e := range j.Events {
					s.events = append(s.events, event{e.Name, jsonAttrs(e.Attributes, 0)})
				}
				b.records = append(b.records, s)
			}
		}
		if len(b.records) > 0 {
			out = append(out, b)
		}
	}
	return out, bad, nil
}

func jsonLogs(body []byte) ([]batch[logRecord], int, error) {
	var req struct {
		ResourceLogs []struct {
			Resource  jsonResource `json:"resource"`
			ScopeLogs []struct {
				Scope jsonScope         `json:"scope"`
				Logs  []json.RawMessage `json:"logRecords"`
			} `json:"scopeLogs"`
		} `json:"resourceLogs"`
	}
	if err := unmarshal(body, &req); err != nil {
		return nil, 0, err
	}
	var out []batch[logRecord]
	n, bad := &budget{}, 0
	for _, rl := range req.ResourceLogs {
		b := batch[logRecord]{resource: jsonAttrs(rl.Resource.Attributes, 0)}
		for _, sl := range rl.ScopeLogs {
			for _, raw := range sl.Logs {
				if err := n.record(); err != nil {
					return nil, 0, err
				}
				var j jsonLog
				if json.Unmarshal(raw, &j) != nil {
					bad++
					continue
				}
				b.records = append(b.records, logRecord{
					time: uint64(j.Time), observed: uint64(j.Observed), severity: j.Severity, severityText: j.SeverityText,
					body: j.Body.value(0), event: j.Event, attrs: jsonAttrs(j.Attributes, 0),
					traceID: strings.ToLower(j.TraceID), spanID: strings.ToLower(j.SpanID), logger: sl.Scope.Name,
				})
			}
		}
		if len(b.records) > 0 {
			out = append(out, b)
		}
	}
	return out, bad, nil
}

func unmarshal(body []byte, v any) error {
	if n := jsonNodes(body); n > maxJSONNodes {
		return fmt.Errorf("%w: %d JSON values; send smaller batches", errTooLarge, n)
	}
	return json.Unmarshal(body, v)
}

// jsonNodes counts the commas and opening brackets outside strings: at least one
// for each value past the first.
func jsonNodes(b []byte) int {
	n, quoted := 0, false
	for i := 0; i < len(b); i++ {
		switch c := b[i]; {
		case c == '"':
			quoted = !quoted
		case !quoted && (c == ',' || c == '{' || c == '['):
			n++
		case quoted && c == '\\':
			i++
		}
	}
	return n
}

func jsonAttrs(in []jsonAttr, depth int) []attr {
	out := make([]attr, 0, len(in))
	for _, a := range in {
		out = append(out, attr{a.Key, a.Value.value(depth)})
	}
	return out
}

func (v jsonValue) value(depth int) any {
	if depth >= maxDepth {
		return tooDeep
	}
	switch {
	case v.String != nil:
		return *v.String
	case v.Bool != nil:
		return *v.Bool
	case v.Int != nil:
		return int64(*v.Int)
	case v.Double != nil:
		return number(float64(*v.Double))
	case v.Bytes != nil:
		return *v.Bytes
	case v.Array != nil:
		list := make([]any, 0, len(v.Array.Values))
		for _, e := range v.Array.Values {
			list = append(list, e.value(depth+1))
		}
		return list
	case v.Map != nil:
		return object(jsonAttrs(v.Map.Values, depth+1))
	}
	return nil
}
