package otlp

import (
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

type obj = map[string]any

func jsonOf(v any) obj {
	switch v := v.(type) {
	case string:
		return obj{"stringValue": v}
	case bool:
		return obj{"boolValue": v}
	case int64:
		return obj{"intValue": strconv.FormatInt(v, 10)}
	case float64:
		return obj{"doubleValue": v}
	case []any:
		list := []any{}
		for _, x := range v {
			list = append(list, jsonOf(x))
		}
		return obj{"arrayValue": obj{"values": list}}
	case map[string]any:
		list := []attr{}
		for k, x := range v {
			list = append(list, attr{k, x})
		}
		return obj{"kvlistValue": obj{"values": jsonList(list)}}
	}
	return obj{}
}

func jsonList(in []attr) []any {
	out := []any{}
	for _, a := range in {
		out = append(out, obj{"key": a.key, "value": jsonOf(a.value)})
	}
	return out
}

func encodeJSON(t *rapid.T, v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// sameModel compares ignoring nil against empty lists of attributes.
func sameModel(a, b any) bool {
	norm := func(v any) any {
		switch v := v.(type) {
		case []batch[span]:
			for i := range v {
				v[i].resource = append([]attr{}, v[i].resource...)
				for j := range v[i].records {
					s := &v[i].records[j]
					s.attrs = append([]attr{}, s.attrs...)
					for k := range s.events {
						s.events[k].attrs = append([]attr{}, s.events[k].attrs...)
					}
				}
			}
		case []batch[point]:
			for i := range v {
				v[i].resource = append([]attr{}, v[i].resource...)
				for j := range v[i].records {
					v[i].records[j].attrs = append([]attr{}, v[i].records[j].attrs...)
				}
			}
		case []batch[logRecord]:
			for i := range v {
				v[i].resource = append([]attr{}, v[i].resource...)
				for j := range v[i].records {
					v[i].records[j].attrs = append([]attr{}, v[i].records[j].attrs...)
				}
			}
		}
		return v
	}
	return reflect.DeepEqual(norm(a), norm(b))
}

// The two encodings are two ways of writing one thing.
func TestJSON_DecodesTheSameModelAsProto(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		spans := genSpans(t)
		var rs []any
		for _, b := range spans {
			var list []any
			for _, s := range b.records {
				var events []any
				for _, e := range s.events {
					events = append(events, obj{"name": e.name, "attributes": jsonList(e.attrs)})
				}
				code := 0
				if s.failed {
					code = statusError
				}
				list = append(list, obj{
					"traceId": strings.ToUpper(s.traceID), "spanId": s.spanID, "parentSpanId": s.parentID, "traceState": s.state, "name": s.name, "kind": s.kind,
					"startTimeUnixNano": strconv.FormatUint(s.start, 10), "endTimeUnixNano": s.end, "flags": s.flags,
					"attributes": jsonList(s.attrs), "events": events, "status": obj{"code": code, "message": s.statusMessage}, "links": []any{obj{}},
				})
			}
			rs = append(rs, obj{"resource": obj{"attributes": jsonList(b.resource)}, "scopeSpans": []any{obj{"spans": list}}})
		}
		if got, bad, err := jsonTraces(encodeJSON(t, obj{"resourceSpans": rs})); err != nil || bad != 0 || !sameModel(got, spans) {
			t.Fatalf("spans (%v, %d bad)\n got %+v\nwant %+v", err, bad, got, spans)
		}
		logs := genLogs(t)
		var rl []any
		for _, b := range logs {
			var scopes []any
			for _, r := range b.records {
				scopes = append(scopes, obj{"scope": obj{"name": r.logger}, "logRecords": []any{obj{
					"timeUnixNano": strconv.FormatUint(r.time, 10), "observedTimeUnixNano": strconv.FormatUint(r.observed, 10),
					"severityNumber": r.severity, "severityText": r.severityText, "body": jsonOf(r.body), "eventName": r.event,
					"attributes": jsonList(r.attrs), "traceId": r.traceID, "spanId": r.spanID,
				}}})
			}
			rl = append(rl, obj{"resource": obj{"attributes": jsonList(b.resource)}, "scopeLogs": scopes})
		}
		if got, bad, err := jsonLogs(encodeJSON(t, obj{"resourceLogs": rl})); err != nil || bad != 0 || !sameModel(got, logs) {
			t.Fatalf("logs (%v, %d bad)\n got %+v\nwant %+v", err, bad, got, logs)
		}
	})
}

func TestJSON_MetricsMatchProto(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		want := genPoints(t)
		var rm []any
		for _, b := range want {
			var scopes []any
			for _, p := range b.records {
				dp := obj{"startTimeUnixNano": strconv.FormatUint(p.start, 10), "timeUnixNano": p.time, "attributes": jsonList(p.attrs)}
				if p.noValue {
					dp["flags"] = flagNoValue
				}
				data := obj{"dataPoints": []any{dp}, "aggregationTemporality": p.temporality}
				field := "sum"
				switch p.kind {
				case histogramPoint:
					field = "histogram"
					counts := []string{}
					for _, c := range p.counts {
						counts = append(counts, strconv.FormatUint(uint64(c), 10))
					}
					dp["bucketCounts"], dp["explicitBounds"] = counts, p.bounds
					if p.hasSum {
						dp["sum"] = p.sum
					}
				case gaugePoint:
					field, dp["asDouble"] = "gauge", p.value
				default:
					data["isMonotonic"], dp["asInt"] = p.kind == counterPoint, strconv.FormatInt(int64(p.value), 10)
				}
				from := obj{"name": p.metric, "version": "1", "attributes": jsonList([]attr{{"team", "x"}})}
				scopes = append(scopes, obj{"scope": from, "metrics": []any{obj{"name": p.metric, field: data}}})
			}
			rm = append(rm, obj{"resource": obj{"attributes": jsonList(b.resource)}, "scopeMetrics": scopes})
		}
		if got, bad, err := jsonMetrics(encodeJSON(t, obj{"resourceMetrics": rm})); err != nil || bad != 0 || !sameModel(got, want) {
			t.Fatalf("points (%v, %d bad)\n got %+v\nwant %+v", err, bad, got, want)
		}
	})
}

func TestJSON_ABadRecordIsRefusedAloneAndABadBodyWhole(t *testing.T) {
	body := `{"resourceSpans":[{"scopeSpans":[{"spans":[{"name":"ok"},{"kind":"SPAN_KIND_SERVER"},{"startTimeUnixNano":"x"},{"name":"ok too","kind":null,"endTimeUnixNano":null}]}]}]}`
	got, bad, err := jsonTraces([]byte(body))
	if err != nil || bad != 2 || len(got) != 1 || len(got[0].records) != 2 {
		t.Errorf("%+v bad=%d %v", got, bad, err)
	}
	logs := `{"resourceLogs":[{"scopeLogs":[{"logRecords":[{"severityNumber":"high"},{"attributes":[{"key":"a","value":{"intValue":1.5}}]},{"body":{"doubleValue":"NaN"},"attributes":[{"key":"n","value":{"intValue":null,"doubleValue":null}}]}]}]}]}`
	l, bad, err := jsonLogs([]byte(logs))
	if err != nil || bad != 2 || len(l[0].records) != 1 || l[0].records[0].body != "NaN" || l[0].records[0].attrs[0].value != nil {
		t.Errorf("%+v bad=%d %v", l, bad, err)
	}
	for _, b := range []string{``, `[]`, `{"resourceSpans":{}}`, `{"resourceSpans":[`} {
		if _, _, err := jsonTraces([]byte(b)); err == nil {
			t.Errorf("%q accepted", b)
		}
	}
}

func TestJSONNodes(t *testing.T) {
	for in, want := range map[string]int{`{}`: 1, `[1,2,[3]]`: 4, `{"a,b[{":"\",{"}`: 1, `"\\",1`: 1} {
		if got := jsonNodes([]byte(in)); got != want {
			t.Errorf("%s: %d, want %d", in, got, want)
		}
	}
}

// Small bodies that would build something huge are refused, in both encodings.
func TestDecode_RefusesWhatItWouldCostTooMuchToHold(t *testing.T) {
	msg := func(key byte, b string) string {
		n := len(b)
		return string([]byte{key, byte(n) | 0x80, byte(n>>7) | 0x80, byte(n>>14) | 0x80, byte(n >> 21)}) + b
	}
	wrap := func(records string) []byte { return []byte(msg(0x0a, msg(0x12, records))) }
	manySpans := strings.Repeat("\x12\x00", maxRecords+1)
	manyAttrs := msg(0x12, strings.Repeat("\x4a\x00", maxValues+1))
	list := msg(0x2a, strings.Repeat("\x0a\x00", maxValues+1))
	for name, body := range map[string][]byte{
		"spans": wrap(manySpans), "attributes": wrap(manyAttrs), "events": wrap(msg(0x12, strings.Repeat("\x5a\x00", maxValues+1))),
		"list elements": wrap(msg(0x12, msg(0x4a, msg(0x12, list)))),
	} {
		if _, err := protoTraces(body); !errors.Is(err, errTooLarge) {
			t.Errorf("proto, too many %s: %v", name, err)
		}
	}
	if got, err := protoTraces(wrap(strings.Repeat("\x12\x00", maxRecords))); err != nil || len(got[0].records) != maxRecords {
		t.Errorf("exactly the limit: %v", err)
	}
	j := func(n int, s string) string { return strings.TrimSuffix(strings.Repeat(s+",", n), ",") }
	for name, body := range map[string]string{
		"spans":  `{"resourceSpans":[{"scopeSpans":[{"spans":[` + j(maxRecords+1, "{}") + `]}]}]}`,
		"values": `{"resourceSpans":[` + j(maxJSONNodes, "0") + `]}`,
	} {
		if _, _, err := jsonTraces([]byte(body)); !errors.Is(err, errTooLarge) {
			t.Errorf("json, too many %s: %v", name, err)
		}
	}
	if _, _, err := jsonLogs([]byte(`{"resourceLogs":[{"scopeLogs":[{"logRecords":[` + j(maxRecords+1, "{}") + `]}]}]}`)); !errors.Is(err, errTooLarge) {
		t.Errorf("json logs: %v", err)
	}
}

func TestDecode_DeepValuesAreCut(t *testing.T) {
	body := `{"stringValue":"x"}`
	msg := "\x0a\x01x"
	for range maxDepth + 3 {
		body = `{"arrayValue":{"values":[` + body + `]}}`
		msg = "\x0a" + string(rune(len(msg))) + msg
		msg = "\x2a" + string(rune(len(msg))) + msg
	}
	l, _, err := jsonLogs([]byte(`{"resourceLogs":[{"scopeLogs":[{"logRecords":[{"body":` + body + `}]}]}]}`))
	if err != nil || !strings.Contains(asText(l[0].records[0].body), tooDeep) {
		t.Errorf("%v %v", l, err)
	}
	if v, err := protoValue([]byte(msg), 0, &budget{}); err != nil || !strings.Contains(asText(v), tooDeep) {
		t.Errorf("%v %v", v, err)
	}
}
