package otlp

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
	"pgregory.net/rapid"

	"github.com/tuvo1106/ozymandias/internal/protowire"
)

// schema is the official OTLP schema, as the Python SDK ships it.
func schema(t testing.TB) *protoregistry.Files {
	t.Helper()
	b, err := os.ReadFile("testdata/golden/otlp.binpb")
	if err != nil {
		t.Fatal(err)
	}
	var set descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(b, &set); err != nil {
		t.Fatal(err)
	}
	files, err := protodesc.NewFiles(&set)
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func message(t testing.TB, files *protoregistry.Files, name string) protoreflect.MessageDescriptor {
	t.Helper()
	d, err := files.FindDescriptorByName(protoreflect.FullName("opentelemetry.proto." + name))
	if err != nil {
		t.Fatal(err)
	}
	return d.(protoreflect.MessageDescriptor)
}

func TestKeys_MatchTheOfficialSchema(t *testing.T) {
	files := schema(t)
	wireType := func(k protoreflect.Kind) uint64 {
		switch k {
		case protoreflect.BoolKind, protoreflect.EnumKind, protoreflect.Int32Kind, protoreflect.Int64Kind, protoreflect.Uint32Kind:
			return protowire.Varint
		case protoreflect.Fixed64Kind, protoreflect.Sfixed64Kind, protoreflect.DoubleKind:
			return protowire.Fixed64
		case protoreflect.Fixed32Kind:
			return protowire.Fixed32
		}
		return protowire.Bytes
	}
	for field, key := range map[string]uint64{
		"collector.trace.v1.ExportTraceServiceRequest.resource_spans":       keyResourceBatches,
		"collector.logs.v1.ExportLogsServiceRequest.resource_logs":          keyResourceBatches,
		"trace.v1.ResourceSpans.resource":                                   keyResource,
		"logs.v1.ResourceLogs.resource":                                     keyResource,
		"trace.v1.ResourceSpans.scope_spans":                                keyScopeBatches,
		"logs.v1.ResourceLogs.scope_logs":                                   keyScopeBatches,
		"trace.v1.ScopeSpans.scope":                                         keyScope,
		"logs.v1.ScopeLogs.scope":                                           keyScope,
		"trace.v1.ScopeSpans.spans":                                         keyRecords,
		"logs.v1.ScopeLogs.log_records":                                     keyRecords,
		"resource.v1.Resource.attributes":                                   keyResourceAttrs,
		"common.v1.InstrumentationScope.name":                               keyScopeName,
		"trace.v1.Span.trace_id":                                            keySpanTraceID,
		"trace.v1.Span.span_id":                                             keySpanID,
		"trace.v1.Span.trace_state":                                         keySpanState,
		"trace.v1.Span.parent_span_id":                                      keySpanParentID,
		"trace.v1.Span.name":                                                keySpanName,
		"trace.v1.Span.kind":                                                keySpanKind,
		"trace.v1.Span.start_time_unix_nano":                                keySpanStart,
		"trace.v1.Span.end_time_unix_nano":                                  keySpanEnd,
		"trace.v1.Span.attributes":                                          keySpanAttrs,
		"trace.v1.Span.events":                                              keySpanEvents,
		"trace.v1.Span.status":                                              keySpanStatus,
		"trace.v1.Span.flags":                                               keySpanFlags,
		"trace.v1.Span.Event.name":                                          keyEventName,
		"trace.v1.Span.Event.attributes":                                    keyEventAttrs,
		"trace.v1.Status.message":                                           keyStatusMessage,
		"trace.v1.Status.code":                                              keyStatusCode,
		"logs.v1.LogRecord.time_unix_nano":                                  keyLogTime,
		"logs.v1.LogRecord.severity_number":                                 keyLogSeverity,
		"logs.v1.LogRecord.severity_text":                                   keyLogSeverityText,
		"logs.v1.LogRecord.body":                                            keyLogBody,
		"logs.v1.LogRecord.attributes":                                      keyLogAttrs,
		"logs.v1.LogRecord.trace_id":                                        keyLogTraceID,
		"logs.v1.LogRecord.span_id":                                         keyLogSpanID,
		"logs.v1.LogRecord.observed_time_unix_nano":                         keyLogObserved,
		"logs.v1.LogRecord.event_name":                                      keyLogEvent,
		"common.v1.KeyValue.key":                                            keyAttrKey,
		"common.v1.KeyValue.value":                                          keyAttrValue,
		"common.v1.AnyValue.string_value":                                   keyValueString,
		"common.v1.AnyValue.bool_value":                                     keyValueBool,
		"common.v1.AnyValue.int_value":                                      keyValueInt,
		"common.v1.AnyValue.double_value":                                   keyValueDouble,
		"common.v1.AnyValue.array_value":                                    keyValueArray,
		"common.v1.AnyValue.kvlist_value":                                   keyValueMap,
		"common.v1.AnyValue.bytes_value":                                    keyValueBytes,
		"common.v1.ArrayValue.values":                                       keyElements,
		"common.v1.KeyValueList.values":                                     keyElements,
		"collector.metrics.v1.ExportMetricsServiceRequest.resource_metrics": keyResourceBatches,
		"metrics.v1.ResourceMetrics.resource":                               keyResource,
		"metrics.v1.ResourceMetrics.scope_metrics":                          keyScopeBatches,
		"metrics.v1.ScopeMetrics.scope":                                     keyScope,
		"metrics.v1.ScopeMetrics.metrics":                                   keyRecords,
		"common.v1.InstrumentationScope.version":                            keyScopeVersion,
		"common.v1.InstrumentationScope.attributes":                         keyScopeAttrs,
		"metrics.v1.Metric.name":                                            keyMetricName,
		"metrics.v1.Metric.gauge":                                           keyMetricGauge,
		"metrics.v1.Metric.sum":                                             keyMetricSum,
		"metrics.v1.Metric.histogram":                                       keyMetricHistogram,
		"metrics.v1.Metric.exponential_histogram":                           keyMetricExponential,
		"metrics.v1.Metric.summary":                                         keyMetricSummary,
		"metrics.v1.Gauge.data_points":                                      keyDataPoints,
		"metrics.v1.Sum.data_points":                                        keyDataPoints,
		"metrics.v1.Histogram.data_points":                                  keyDataPoints,
		"metrics.v1.ExponentialHistogram.data_points":                       keyDataPoints,
		"metrics.v1.Summary.data_points":                                    keyDataPoints,
		"metrics.v1.Sum.aggregation_temporality":                            keyTemporality,
		"metrics.v1.Histogram.aggregation_temporality":                      keyTemporality,
		"metrics.v1.Sum.is_monotonic":                                       keyMonotonic,
		"metrics.v1.NumberDataPoint.start_time_unix_nano":                   keyPointStart,
		"metrics.v1.NumberDataPoint.time_unix_nano":                         keyPointTime,
		"metrics.v1.NumberDataPoint.as_double":                              keyNumberDouble,
		"metrics.v1.NumberDataPoint.as_int":                                 keyNumberInt,
		"metrics.v1.NumberDataPoint.attributes":                             keyNumberAttrs,
		"metrics.v1.NumberDataPoint.flags":                                  keyNumberFlags,
		"metrics.v1.HistogramDataPoint.start_time_unix_nano":                keyPointStart,
		"metrics.v1.HistogramDataPoint.time_unix_nano":                      keyPointTime,
		"metrics.v1.HistogramDataPoint.sum":                                 keyHistSum,
		"metrics.v1.HistogramDataPoint.bucket_counts":                       keyHistCount,
		"metrics.v1.HistogramDataPoint.explicit_bounds":                     keyHistBound,
		"metrics.v1.HistogramDataPoint.attributes":                          keyHistAttrs,
		"metrics.v1.HistogramDataPoint.flags":                               keyHistFlags,
	} {
		i := strings.LastIndexByte(field, '.')
		f := message(t, files, field[:i]).Fields().ByName(protoreflect.Name(field[i+1:]))
		if f == nil {
			t.Errorf("%s is not in the schema", field)
			continue
		}
		if want := uint64(f.Number())<<3 | wireType(f.Kind()); key != want {
			t.Errorf("%s: key %d, the schema says %d", field, key, want)
		}
	}
	flags := files
	d, err := flags.FindDescriptorByName("opentelemetry.proto.trace.v1.SpanFlags")
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[protoreflect.Name]int{"SPAN_FLAGS_CONTEXT_HAS_IS_REMOTE_MASK": flagHasIsRemote, "SPAN_FLAGS_CONTEXT_IS_REMOTE_MASK": flagIsRemote} {
		if v := d.(protoreflect.EnumDescriptor).Values().ByName(name); v == nil || int(v.Number()) != want {
			t.Errorf("%s = %v, want %d", name, v, want)
		}
	}
}

// encoder writes the decoder's own model with the official library.
type encoder struct {
	t     testing.TB
	files *protoregistry.Files
}

func (e encoder) new(name string) *dynamicpb.Message {
	return dynamicpb.NewMessage(message(e.t, e.files, name))
}

func set(m protoreflect.Message, field string, v any) {
	f := m.Descriptor().Fields().ByName(protoreflect.Name(field))
	if sub, ok := v.(*dynamicpb.Message); ok {
		m.Set(f, protoreflect.ValueOfMessage(sub))
		return
	}
	if n, ok := v.(int); ok && f.Kind() == protoreflect.EnumKind {
		m.Set(f, protoreflect.ValueOfEnum(protoreflect.EnumNumber(n)))
		return
	}
	m.Set(f, protoreflect.ValueOf(v))
}

func add(m protoreflect.Message, field string, sub *dynamicpb.Message) {
	m.Mutable(m.Descriptor().Fields().ByName(protoreflect.Name(field))).List().Append(protoreflect.ValueOfMessage(sub))
}

func (e encoder) value(v any) *dynamicpb.Message {
	m := e.new("common.v1.AnyValue")
	switch v := v.(type) {
	case string:
		set(m, "string_value", v)
	case bool:
		set(m, "bool_value", v)
	case int64:
		set(m, "int_value", v)
	case float64:
		set(m, "double_value", v)
	case []any:
		list := e.new("common.v1.ArrayValue")
		for _, x := range v {
			add(list, "values", e.value(x))
		}
		set(m, "array_value", list)
	case map[string]any:
		list := e.new("common.v1.KeyValueList")
		for k, x := range v {
			add(list, "values", e.attr(attr{k, x}))
		}
		set(m, "kvlist_value", list)
	}
	return m
}

func (e encoder) attr(a attr) *dynamicpb.Message {
	m := e.new("common.v1.KeyValue")
	set(m, "key", a.key)
	set(m, "value", e.value(a.value))
	return m
}

func (e encoder) attrs(m protoreflect.Message, in []attr) {
	for _, a := range in {
		add(m, "attributes", e.attr(a))
	}
}

func (e encoder) resource(in []attr) *dynamicpb.Message {
	m := e.new("resource.v1.Resource")
	e.attrs(m, in)
	return m
}

func (e encoder) marshal(m proto.Message) []byte {
	b, err := proto.Marshal(m)
	if err != nil {
		e.t.Fatal(err)
	}
	return b
}

func hexBytes(s string) []byte {
	var b []byte
	_, _ = fmt.Sscanf(s, "%x", &b)
	return b
}

func (e encoder) traces(in []batch[span]) []byte {
	req := e.new("collector.trace.v1.ExportTraceServiceRequest")
	for _, b := range in {
		rs, ss := e.new("trace.v1.ResourceSpans"), e.new("trace.v1.ScopeSpans")
		set(rs, "resource", e.resource(b.resource))
		for _, s := range b.records {
			m := e.new("trace.v1.Span")
			set(m, "trace_id", hexBytes(s.traceID))
			set(m, "span_id", hexBytes(s.spanID))
			set(m, "parent_span_id", hexBytes(s.parentID))
			set(m, "name", s.name)
			set(m, "kind", s.kind)
			set(m, "start_time_unix_nano", s.start)
			set(m, "end_time_unix_nano", s.end)
			set(m, "flags", s.flags)
			// Fields this decoder does not read must not disturb it.
			set(m, "trace_state", s.state)
			set(m, "dropped_attributes_count", uint32(3))
			link := e.new("trace.v1.Span.Link")
			set(link, "trace_id", []byte("0123456789abcdef"))
			add(m, "links", link)
			e.attrs(m, s.attrs)
			for _, ev := range s.events {
				em := e.new("trace.v1.Span.Event")
				set(em, "time_unix_nano", uint64(5))
				set(em, "name", ev.name)
				e.attrs(em, ev.attrs)
				add(m, "events", em)
			}
			st := e.new("trace.v1.Status")
			set(st, "message", s.statusMessage)
			if s.failed {
				set(st, "code", statusError)
			}
			set(m, "status", st)
			add(ss, "spans", m)
		}
		add(rs, "scope_spans", ss)
		add(req, "resource_spans", rs)
	}
	return e.marshal(req)
}

func (e encoder) logs(in []batch[logRecord]) []byte {
	req := e.new("collector.logs.v1.ExportLogsServiceRequest")
	for _, b := range in {
		rl := e.new("logs.v1.ResourceLogs")
		set(rl, "resource", e.resource(b.resource))
		for _, r := range b.records {
			sl, scope, m := e.new("logs.v1.ScopeLogs"), e.new("common.v1.InstrumentationScope"), e.new("logs.v1.LogRecord")
			set(scope, "name", r.logger)
			set(sl, "scope", scope)
			set(m, "time_unix_nano", r.time)
			set(m, "observed_time_unix_nano", r.observed)
			set(m, "severity_number", r.severity)
			set(m, "severity_text", r.severityText)
			set(m, "body", e.value(r.body))
			set(m, "event_name", r.event)
			set(m, "trace_id", hexBytes(r.traceID))
			set(m, "span_id", hexBytes(r.spanID))
			e.attrs(m, r.attrs)
			add(sl, "log_records", m)
			add(rl, "scope_logs", sl)
		}
		add(req, "resource_logs", rl)
	}
	return e.marshal(req)
}

// Generators of the model. Repeated keys are avoided inside a map value only,
// because a Go map cannot hold them.
var (
	genText  = rapid.String()
	genValue = rapid.Custom(func(t *rapid.T) any { return drawValue(t, 3) })
	genAttrs = rapid.Map(rapid.SliceOfN(rapid.Custom(func(t *rapid.T) attr {
		return attr{genText.Draw(t, "key"), genValue.Draw(t, "value")}
	}), 0, 5), func(a []attr) []attr {
		if len(a) == 0 {
			return nil
		}
		return a
	})
)

func drawValue(t *rapid.T, depth int) any {
	kind := rapid.IntRange(0, 6).Draw(t, "kind")
	if depth == 0 {
		kind %= 5
	}
	switch kind {
	case 0:
		return nil
	case 1:
		return genText.Draw(t, "s")
	case 2:
		return rapid.Bool().Draw(t, "b")
	case 3:
		return rapid.Int64().Draw(t, "i")
	case 4:
		return rapid.Float64().Draw(t, "f")
	case 5:
		list := []any{}
		for range rapid.IntRange(0, 3).Draw(t, "len") {
			list = append(list, drawValue(t, depth-1))
		}
		return list
	}
	m := map[string]any{}
	for range rapid.IntRange(0, 3).Draw(t, "len") {
		m[genText.Draw(t, "k")] = drawValue(t, depth-1)
	}
	return m
}

func genHex(n int) *rapid.Generator[string] {
	return rapid.Map(rapid.SliceOfN(rapid.Byte(), n, n), func(b []byte) string { return fmt.Sprintf("%x", b) })
}

func genSpans(t *rapid.T) []batch[span] {
	var out []batch[span]
	for range rapid.IntRange(0, 3).Draw(t, "resources") {
		b := batch[span]{resource: genAttrs.Draw(t, "resource")}
		for range rapid.IntRange(1, 4).Draw(t, "spans") {
			s := span{
				traceID: genHex(16).Draw(t, "trace"), spanID: genHex(8).Draw(t, "span"), name: genText.Draw(t, "name"),
				kind: rapid.IntRange(0, 5).Draw(t, "kind"), start: rapid.Uint64().Draw(t, "start"), end: rapid.Uint64().Draw(t, "end"),
				flags: rapid.Uint32().Draw(t, "flags"), attrs: genAttrs.Draw(t, "attrs"), failed: rapid.Bool().Draw(t, "failed"),
				statusMessage: genText.Draw(t, "status"), state: genText.Draw(t, "state"),
			}
			if rapid.Bool().Draw(t, "child") {
				s.parentID = genHex(8).Draw(t, "parent")
			}
			for range rapid.IntRange(0, 2).Draw(t, "events") {
				s.events = append(s.events, event{genText.Draw(t, "event"), genAttrs.Draw(t, "eventAttrs")})
			}
			b.records = append(b.records, s)
		}
		out = append(out, b)
	}
	return out
}

func genLogs(t *rapid.T) []batch[logRecord] {
	var out []batch[logRecord]
	for range rapid.IntRange(0, 3).Draw(t, "resources") {
		b := batch[logRecord]{resource: genAttrs.Draw(t, "resource")}
		for range rapid.IntRange(1, 4).Draw(t, "logs") {
			b.records = append(b.records, logRecord{
				time: rapid.Uint64().Draw(t, "time"), observed: rapid.Uint64().Draw(t, "observed"), severity: rapid.IntRange(0, 24).Draw(t, "severity"),
				severityText: genText.Draw(t, "text"), body: genValue.Draw(t, "body"), event: genText.Draw(t, "event"), attrs: genAttrs.Draw(t, "attrs"),
				traceID: genHex(16).Draw(t, "trace"), spanID: genHex(8).Draw(t, "span"), logger: genText.Draw(t, "logger"),
			})
		}
		out = append(out, b)
	}
	return out
}

func TestProto_DecodesWhatTheOfficialLibraryEncodes(t *testing.T) {
	e := encoder{t, schema(t)}
	rapid.Check(t, func(t *rapid.T) {
		spans := genSpans(t)
		if got, err := protoTraces(e.traces(spans)); err != nil || !reflect.DeepEqual(got, spans) {
			t.Fatalf("spans (%v)\n got %+v\nwant %+v", err, got, spans)
		}
		logs := genLogs(t)
		if got, err := protoLogs(e.logs(logs)); err != nil || !reflect.DeepEqual(got, logs) {
			t.Fatalf("logs (%v)\n got %+v\nwant %+v", err, got, logs)
		}
	})
}

func addNumber(m protoreflect.Message, field string, v any) {
	m.Mutable(m.Descriptor().Fields().ByName(protoreflect.Name(field))).List().Append(protoreflect.ValueOf(v))
}

func (e encoder) metrics(in []batch[point]) []byte {
	req := e.new("collector.metrics.v1.ExportMetricsServiceRequest")
	for _, b := range in {
		rm := e.new("metrics.v1.ResourceMetrics")
		set(rm, "resource", e.resource(b.resource))
		for _, p := range b.records {
			sm, m := e.new("metrics.v1.ScopeMetrics"), e.new("metrics.v1.Metric")
			from := e.new("common.v1.InstrumentationScope")
			set(from, "name", p.metric)
			set(from, "version", "1")
			add(from, "attributes", e.attr(attr{"team", "x"}))
			set(sm, "scope", from)
			set(m, "name", p.metric)
			set(m, "unit", "s")
			data, dp := e.point(p)
			set(dp, "start_time_unix_nano", p.start)
			set(dp, "time_unix_nano", p.time)
			e.attrs(dp, p.attrs)
			if p.noValue {
				set(dp, "flags", uint32(flagNoValue))
			}
			add(data.m, "data_points", dp)
			set(m, data.field, data.m)
			add(sm, "metrics", m)
			add(rm, "scope_metrics", sm)
		}
		add(req, "resource_metrics", rm)
	}
	return e.marshal(req)
}

type metricData struct {
	field string
	m     *dynamicpb.Message
}

func (e encoder) point(p point) (metricData, *dynamicpb.Message) {
	switch p.kind {
	case histogramPoint:
		m, dp := e.new("metrics.v1.Histogram"), e.new("metrics.v1.HistogramDataPoint")
		set(m, "aggregation_temporality", p.temporality)
		if p.hasSum {
			set(dp, "sum", p.sum)
		}
		set(dp, "count", uint64(9))
		set(dp, "min", -1.0)
		for _, c := range p.counts {
			addNumber(dp, "bucket_counts", uint64(c))
		}
		for _, b := range p.bounds {
			addNumber(dp, "explicit_bounds", b)
		}
		return metricData{"histogram", m}, dp
	case gaugePoint:
		dp := e.new("metrics.v1.NumberDataPoint")
		set(dp, "as_double", p.value)
		return metricData{"gauge", e.new("metrics.v1.Gauge")}, dp
	}
	m, dp := e.new("metrics.v1.Sum"), e.new("metrics.v1.NumberDataPoint")
	set(m, "aggregation_temporality", p.temporality)
	set(m, "is_monotonic", p.kind == counterPoint)
	set(dp, "as_int", int64(p.value))
	return metricData{"sum", m}, dp
}

func genPoints(t *rapid.T) []batch[point] {
	var out []batch[point]
	for range rapid.IntRange(0, 3).Draw(t, "resources") {
		b := batch[point]{resource: genAttrs.Draw(t, "resource")}
		for range rapid.IntRange(1, 4).Draw(t, "points") {
			p := point{
				metric: genText.Draw(t, "name"), kind: rapid.SampledFrom([]pointKind{gaugePoint, counterPoint, upDownPoint, histogramPoint}).Draw(t, "kind"),
				start: rapid.Uint64().Draw(t, "start"), time: rapid.Uint64().Draw(t, "time"), attrs: genAttrs.Draw(t, "attrs"), noValue: rapid.Bool().Draw(t, "no value"),
			}
			p.scope = (&scope{name: p.metric, version: "1", attrs: []attr{{"team", "x"}}}).id()
			if p.kind != gaugePoint {
				p.temporality = rapid.IntRange(0, 2).Draw(t, "temporality")
			}
			switch p.kind {
			case histogramPoint:
				if p.hasSum = rapid.Bool().Draw(t, "has sum"); p.hasSum {
					p.sum = rapid.Float64Range(-1e9, 1e9).Draw(t, "sum")
				}
				for range rapid.IntRange(0, 4).Draw(t, "buckets") {
					p.counts = append(p.counts, float64(rapid.Uint32().Draw(t, "count")))
					p.bounds = append(p.bounds, rapid.Float64Range(-1e9, 1e9).Draw(t, "bound"))
				}
			case gaugePoint:
				p.value = rapid.Float64Range(-1e9, 1e9).Draw(t, "value")
			default:
				p.value = float64(rapid.Int32().Draw(t, "value"))
			}
			b.records = append(b.records, p)
		}
		out = append(out, b)
	}
	return out
}

func TestProto_Metrics(t *testing.T) {
	e := encoder{t, schema(t)}
	rapid.Check(t, func(t *rapid.T) {
		want := genPoints(t)
		if got, err := protoMetrics(e.metrics(want)); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("points (%v)\n got %+v\nwant %+v", err, got, want)
		}
	})
}

// What the official encoder never writes but a sender may: lists that are not
// packed, a metric's name and type details after its points, a point with no number.
func TestProto_MetricsWrittenAnotherWay(t *testing.T) {
	u, b := protowire.AppendUint, protowire.AppendBytes[string]
	str := func(b []byte) string { return string(b) }
	fixed := func(key uint64, f float64) []byte {
		return binary.LittleEndian.AppendUint64([]byte{byte(key)}, math.Float64bits(f))
	}
	count := func(n uint64) []byte { return binary.LittleEndian.AppendUint64([]byte{byte(keyHistCount)}, n) }
	dp := string(slices.Concat(count(1), count(2), fixed(keyHistBound, 0.5), fixed(keyHistSum, 3)))
	hist := b(b(nil, 9, str(u(b(nil, 1, dp), 2, deltaTemporality))), 1, "late")
	empty := b(b(nil, 1, "empty"), 5, str(b(nil, 1, "")))
	summary := b(b(nil, 1, "sum"), 11, str(b(nil, 1, "\xff")))
	request := func(metrics ...[]byte) []byte {
		var scope []byte
		for _, m := range metrics {
			scope = b(scope, 2, str(m))
		}
		return b(nil, 1, str(b(nil, 2, str(scope))))
	}
	backwards := b(b(nil, 1, "c"), 7, str(b(u(u(nil, 3, 1), 2, deltaTemporality), 1, str(fixed(keyNumberDouble, 4)))))
	body := request(hist, empty, summary, backwards)
	got, err := protoMetrics(body)
	if err != nil || len(got) != 1 || len(got[0].records) != 4 {
		t.Fatalf("%+v %v", got, err)
	}
	p := got[0].records[0]
	if p.metric != "late" || p.temporality != deltaTemporality || !slices.Equal(p.counts, []float64{1, 2}) || !slices.Equal(p.bounds, []float64{0.5}) || p.sum != 3 {
		t.Errorf("%+v", p)
	}
	if usable(&got[0].records[1]) == nil {
		t.Error("a point with no number was taken")
	}
	if got[0].records[2].kind != unsupportedPoint {
		t.Errorf("%+v", got[0].records[2])
	}
	if p := got[0].records[3]; p.kind != counterPoint || p.temporality != deltaTemporality || p.value != 4 {
		t.Errorf("%+v", p)
	}
	for name, bad := range map[string][]byte{
		"a packed list cut short": request(b(nil, 9, str(b(nil, 1, str(b(nil, 6, "1234567")))))),
		"a point cut short":       request(b(nil, 7, str(b(nil, 1, "\x11")))),
	} {
		if _, err := protoMetrics(bad); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
	zeros := strings.Repeat("\x00", 8*(maxValues+1))
	if _, err := protoMetrics(request(b(nil, 9, str(b(nil, 1, str(b(nil, 6, zeros))))))); !errors.Is(err, errTooLarge) {
		t.Errorf("%d buckets: %v", maxValues+1, err)
	}
}

func TestProto_NonFiniteDoublesBecomeText(t *testing.T) {
	e := encoder{t, schema(t)}
	for _, f := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		in := []batch[logRecord]{{records: []logRecord{{body: f}}}}
		got, err := protoLogs(e.logs(in))
		if err != nil || got[0].records[0].body != fmt.Sprint(f) {
			t.Errorf("%v: %v %v", f, got, err)
		}
	}
}
