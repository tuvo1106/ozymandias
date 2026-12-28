package wire

import (
	"testing"
	"time"
)

// v1 is additive (docs/plan/extensibility.md §4): a newer sender's extra fields must not cost
// an older receiver the data around them, on any endpoint and at any depth.
func TestDecoders_IgnoreUnknownFields(t *testing.T) {
	opts := DecodeOptions{Now: time.Unix(1790000000, 0)}
	span := `{"new":{"a":[1]},"trace_id":"0af7651916cd43dd8448eb211c80319c","span_id":"b7ad6b7169203331","parent_id":null,"service":"s","name":"n","resource":"r","type":"web","start":1790000000000000,"duration":5,"error":0}`
	for name, c := range map[string]struct {
		body   string
		decode func([]byte) (kept, refused int, err error)
	}{
		"series": {`{"new":1,"series":[{"new":[2],"metric":"m","type":"count","interval":10,"tags":["host:h"],"points":[[1790000000,1]]}]}`,
			func(b []byte) (int, int, error) { s, r, err := DecodeSeries(b, opts); return len(s), len(r), err }},
		"sketches": {`{"new":1,"sketches":[{"new":[2],"metric":"m","interval":10,"tags":["host:h"],"points":[{"new":3,"ts":1790000000,"sketch":{"new":4,"gamma":1.02,"count":1,"sum":1,"min":1,"max":1,"zero_count":0,"bins":[[0,1]],"neg_bins":[]}}]}]}`,
			func(b []byte) (int, int, error) { s, r, err := DecodeSketches(b, opts); return len(s), len(r), err }},
		"logs": {`{"new":1,"logs":[{"new":{"a":1},"ts":1790000000000,"message":"m","status":"info","service":"s"}]}`,
			func(b []byte) (int, int, error) { s, r, err := DecodeLogs(b, opts); return len(s), len(r), err }},
		"traces (to the agent)": {`{"new":1,"tracer":{"new":2,"lang":"go","version":"1"},"traces":[[` + span + `]]}`,
			func(b []byte) (int, int, error) { _, s, r, err := DecodeTraces(b, opts); return len(s), len(r), err }},
		"traces (to ozyd)": {`{"new":1,"env":"dev","host":"h","spans":[` + span + `]}`,
			func(b []byte) (int, int, error) { s, r, err := DecodeSpans(b, opts); return len(s.Spans), len(r), err }},
	} {
		if kept, refused, err := c.decode([]byte(c.body)); kept != 1 || refused != 0 || err != nil {
			t.Errorf("%s: kept %d, refused %d, %v", name, kept, refused, err)
		}
	}
}
