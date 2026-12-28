package otlp

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
)

// A newer SDK's extra fields must not cost us the data around them, so what real SDKs sent has to
// decode the same with an unknown field of every wire type added to every message in it.
func TestDecode_IgnoresUnknownFields(t *testing.T) {
	check := func(file string, as func([]byte) (any, int, error), body, newer []byte) {
		t.Helper()
		want, _, err := as(body)
		if err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		if len(newer) <= len(body) {
			t.Fatalf("%s: nothing was added", file)
		}
		if got, bad, err := as(newer); err != nil || bad != 0 || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %d refused, %v\n got %+v\nwant %+v", file, bad, err, got, want)
		}
	}
	official := schema(t)
	files, _ := filepath.Glob("testdata/golden/*-*.*")
	seen := 0
	for _, file := range files {
		if strings.HasSuffix(file, ".want.json") {
			continue
		}
		seen++
		body := golden(t, filepath.Base(file))
		isJSON := strings.HasSuffix(file, ".json")
		name := "collector.trace.v1.ExportTraceServiceRequest"
		as := func(b []byte) (any, int, error) { return decode(b, isJSON, protoTraces, jsonTraces) }
		switch {
		case strings.Contains(file, "-metrics."):
			name = "collector.metrics.v1.ExportMetricsServiceRequest"
			as = func(b []byte) (any, int, error) { return decode(b, isJSON, protoMetrics, jsonMetrics) }
		case strings.Contains(file, "-logs."):
			name = "collector.logs.v1.ExportLogsServiceRequest"
			as = func(b []byte) (any, int, error) { return decode(b, isJSON, protoLogs, jsonLogs) }
		}
		if isJSON {
			var v any
			if err := json.Unmarshal(body, &v); err != nil {
				t.Fatal(err)
			}
			body, _ = json.Marshal(v)
			withUnknownJSON(v)
			newer, _ := json.Marshal(v)
			check(file, as, body, newer)
			continue
		}
		m := dynamicpb.NewMessage(message(t, official, name))
		if err := proto.Unmarshal(body, m); err != nil {
			t.Fatal(err)
		}
		withUnknownProto(m)
		newer, err := proto.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		check(file, as, body, newer)
	}
	if seen != 7 {
		t.Errorf("%d captures, want 7", seen)
	}
}

func withUnknownJSON(v any) {
	switch v := v.(type) {
	case []any:
		for _, x := range v {
			withUnknownJSON(x)
		}
	case map[string]any:
		for _, x := range v {
			withUnknownJSON(x)
		}
		v["aNewField"] = map[string]any{"values": []any{1, "x", nil}}
		v["zNewField"] = 7
	}
}

func withUnknownProto(m protoreflect.Message) {
	m.Range(func(f protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		switch {
		case f.Message() == nil:
		case f.IsList():
			for i := 0; i < v.List().Len(); i++ {
				withUnknownProto(v.List().Get(i).Message())
			}
		default:
			withUnknownProto(v.Message())
		}
		return true
	})
	b := protowire.AppendVarint(protowire.AppendTag(nil, 1999, protowire.VarintType), 300)
	b = protowire.AppendFixed64(protowire.AppendTag(b, 2000, protowire.Fixed64Type), 1)
	b = protowire.AppendBytes(protowire.AppendTag(b, 2001, protowire.BytesType), []byte("new"))
	b = protowire.AppendFixed32(protowire.AppendTag(b, 2002, protowire.Fixed32Type), 1)
	m.SetUnknown(b)
}
