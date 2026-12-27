package otlp

import (
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/tuvo1106/ozymandias/pkg/wire"
)

var (
	now  = time.Unix(1_790_000_000, 0)
	opts = wire.DecodeOptions{Now: now, MaxAge: 24 * time.Hour}
)

const (
	tid = "0123456789abcdef0123456789abcdef"
	sid = "0123456789abcdef"
	pid = "00000000000000aa"
)

func aSpan(kind int, attrs ...attr) span {
	return span{traceID: tid, spanID: sid, name: "op", kind: kind, start: uint64(now.UnixNano()), end: uint64(now.UnixNano()) + 2_500_000, attrs: attrs}
}

func mapOne(t *testing.T, s span, resource ...attr) wire.Span {
	t.Helper()
	m := newMapper(t)
	chunks, refused := m.spans(batch[span]{resource, []span{s}}, opts)
	if len(chunks) != 1 || len(chunks[0]) != 1 {
		t.Fatalf("%d chunks, refused %v", len(chunks), refused)
	}
	return chunks[0][0]
}

func TestSpan_NameResourceAndType(t *testing.T) {
	s := func(k string, v any) attr { return attr{k, v} }
	for _, c := range []struct {
		kind                 int
		attrs                []attr
		name, resource, typ_ string
	}{
		{kindServer, []attr{s("http.request.method", "get"), s("http.route", "/a/:id")}, "http.request", "GET /a/:id", "web"},
		{kindServer, []attr{s("http.method", "GET"), s("http.target", "/a/7?x=1")}, "http.request", "GET /a/:id", "web"},
		{kindServer, []attr{s("http.method", "GET"), s("http.url", "http://h/a/7")}, "http.request", "GET /a/:id", "web"},
		{kindServer, []attr{s("http.method", "GET")}, "http.request", "op", "web"},
		{kindServer, []attr{s("http.method", "\x00EVIL"), s("http.route", "/a")}, "http.request", "OTHER /a", "web"},
		{kindServer, []attr{s("rpc.system", "grpc")}, "rpc.server", "op", "web"},
		{kindServer, nil, "server.request", "op", "web"},
		{kindClient, []attr{s("http.method", "GET"), s("http.url", "https://u:p@api.example:8443/x?k=1#f")}, "http.client", "GET api.example", "http"},
		{kindClient, []attr{s("http.request.method", "GET"), s("server.address", "api.example")}, "http.client", "GET api.example", "http"},
		{kindClient, []attr{s("rpc.system.name", "grpc")}, "rpc.client", "op", "http"},
		{kindClient, nil, "client.request", "op", "custom"},
		{kindClient, []attr{s("db.system", "postgresql"), s("db.statement", "SELECT 1")}, "postgres.query", "SELECT 1", "db"},
		{kindInternal, []attr{s("db.system.name", "microsoft.sql_server")}, "mssql.query", "op", "db"},
		{kindClient, []attr{s("db.system", "their-own-db")}, "db.query", "op", "db"},
		{kindClient, []attr{s("db.system", "redis"), s("db.statement", "set session:9 secret")}, "redis.command", "SET", "cache"},
		{kindClient, []attr{s("db.system", "redis")}, "redis.command", "op", "cache"},
		{kindProducer, []attr{s("messaging.system", "aws_sqs")}, "sqs.enqueue", "op", "queue"},
		{kindConsumer, []attr{s("messaging.system", "their-own-queue")}, "queue.job", "op", "worker"},
		{kindConsumer, []attr{s("messaging.system", "celery"), s("celery.task_name", "mail.send")}, "celery.job", "mail.send", "worker"},
		{kindProducer, []attr{s("messaging.system", "sidekiq"), s("messaging.sidekiq.job_class", "MailJob")}, "sidekiq.enqueue", "MailJob", "queue"},
		// What opentelemetry-instrumentation-celery sends: no messaging.system.
		{kindProducer, []attr{s("celery.action", "apply_async"), s("celery.task_name", "mail.send"), s("messaging.destination", "celery")}, "celery.enqueue", "mail.send", "queue"},
		{kindConsumer, []attr{s("celery.action", "run"), s("celery.task_name", "mail.send"), s("messaging.message.id", "1")}, "celery.job", "mail.send", "worker"},
		{kindInternal, nil, "internal", "op", "custom"},
		{0, nil, "internal", "op", "custom"},
		{99, nil, "internal", "op", "custom"},
	} {
		got := mapOne(t, aSpan(c.kind, c.attrs...))
		if got.Name != c.name || got.Resource != c.resource || got.Type != c.typ_ {
			t.Errorf("kind %d %v: %q %q %q, want %q %q %q", c.kind, c.attrs, got.Name, got.Resource, got.Type, c.name, c.resource, c.typ_)
		}
	}
	empty := aSpan(kindInternal)
	empty.name = ""
	if got := mapOne(t, empty); got.Resource != "internal" {
		t.Errorf("a span with no name: resource %q", got.Resource)
	}
}

// A name becomes a metric's. Whatever senders say, the names stay a small set.
func TestSpan_NamesAreBounded(t *testing.T) {
	names := map[string]bool{}
	for i := range 2000 {
		junk := fmt.Sprintf("x%d", i)
		s := aSpan(i%7, attr{"db.system", junk}, attr{"messaging.system", junk}, attr{"http.method", junk}, attr{"rpc.system", junk})
		if i%2 == 0 {
			s.attrs = s.attrs[1:]
		}
		s.name = junk
		names[mapOne(t, s).Name] = true
	}
	if len(names) > 12 {
		t.Errorf("%d names: %v", len(names), names)
	}
}

func TestSpan_FieldsAndAttributes(t *testing.T) {
	s := aSpan(kindInternal,
		attr{"n", int64(7)}, attr{"big", int64(1<<53 + 1)}, attr{"f", 0.5}, attr{"nan", "NaN"}, attr{"b", false}, attr{"none", nil},
		attr{"list", []any{int64(1), "a"}}, attr{"_top_level", int64(1)}, attr{"_sampling_priority", int64(2)}, attr{"_measured", int64(1)},
		attr{"dup", "first"}, attr{"dup", "last"})
	s.parentID = "0000000000000000"
	s.failed, s.statusMessage = true, "it broke"
	got := mapOne(t, s, attr{"service.name", "shop"}, attr{"service.version", "1"}, attr{"deployment.environment", "old"}, attr{"deployment.environment.name", "new"},
		attr{"process.command_line", "run --password=x"}, attr{"host.name", "h"})
	wantMeta := map[string]string{
		"span.kind": "internal", "big": "9007199254740993", "nan": "NaN", "b": "false", "list": `[1,"a"]`, "dup": "last",
		"error.message": "it broke", "env": "new", "version": "1", "host.name": "h",
	}
	if !maps.Equal(got.Meta, wantMeta) {
		t.Errorf("meta = %v\nwant   %v", got.Meta, wantMeta)
	}
	if want := (map[string]float64{"n": 7, "f": 0.5, "_top_level": 1}); !maps.Equal(got.Metrics, want) {
		t.Errorf("metrics = %v, want %v", got.Metrics, want)
	}
	if got.Service != "shop" || got.ParentID != "" || got.Error != 1 || got.Start != now.UnixMicro() || got.Duration != 2500 {
		t.Errorf("%+v", got)
	}
	if got := mapOne(t, aSpan(0)); got.Service != unknownService {
		t.Errorf("no service.name: %q", got.Service)
	}
}

func TestSpan_SecretsAreRedacted(t *testing.T) {
	s := aSpan(kindClient, attr{"db.system", "postgresql"}, attr{"db.statement", "UPDATE u SET password='hunter2' WHERE email='a@b.example'"},
		attr{"http.request.header.authorization", []any{"Bearer hunter2"}}, attr{"customer_phone", int64(5550001)}, attr{"note", "mail a@b.example"},
		attr{"url.query", "token=hunter2"})
	s.events = []event{{"exception", []attr{{"exception.message", "bad token: hunter2"}}}, {"other", []attr{{"exception.type", "hunter2"}}}}
	got := fmt.Sprintf("%+v", mapOne(t, s))
	for _, secret := range []string{"hunter2", "a@b.example", "555"} {
		if strings.Contains(got, secret) {
			t.Errorf("%q survived in %s", secret, got)
		}
	}
	if !strings.Contains(got, "customer_phone:[REDACTED]") {
		t.Errorf("the key should stay: %s", got)
	}
}

func TestSpan_EntrySpans(t *testing.T) {
	m := newMapper(t)
	mk := func(id string, kind int, parent string, flags uint32) span {
		s := aSpan(kind)
		s.spanID, s.parentID, s.flags = id, parent, flags
		return s
	}
	for _, c := range []struct {
		name string
		s    span
		want bool
	}{
		{"root", mk(sid, kindInternal, "", 0), true},
		{"parent known remote", mk(sid, kindInternal, pid, flagHasIsRemote|flagIsRemote), true},
		{"parent known local", mk(sid, kindServer, pid, flagHasIsRemote), false},
		{"server, parent elsewhere", mk(sid, kindServer, "00000000000000bb", 0), true},
		{"consumer, parent elsewhere", mk(sid, kindConsumer, "00000000000000bb", 0), true},
		{"internal, parent in another batch", mk(sid, kindInternal, "00000000000000bb", 0), false},
		{"server, parent in this batch", mk(sid, kindServer, pid, 0), false},
	} {
		chunks, _ := m.spans(batch[span]{nil, []span{mk(pid, kindInternal, "", 0), c.s}}, opts)
		if got := chunks[0][1].TopLevel(); got != c.want {
			t.Errorf("%s: entry = %v", c.name, got)
		}
	}
}

func TestSpans_ChunksAndRefusals(t *testing.T) {
	m := newMapper(t)
	other := aSpan(0)
	other.traceID = strings.Repeat("a", 32)
	unended, old, noID, second := aSpan(0), aSpan(0), aSpan(0), aSpan(0)
	unended.end = 0
	old.start, old.end = uint64(now.Add(-48*time.Hour).UnixNano()), uint64(now.Add(-47*time.Hour).UnixNano())
	noID.spanID = ""
	second.spanID = pid
	chunks, refused := m.spans(batch[span]{nil, []span{aSpan(0), other, unended, old, noID, second}}, opts)
	if len(chunks) != 2 || len(chunks[0]) != 2 || len(chunks[1]) != 1 || len(refused) != 3 {
		t.Errorf("%d chunks, refused %v", len(chunks), refused)
	}
}

// The wire limits cut in key order; the agent's own fields must survive that.
func TestSpan_ManyAttributesDoNotPushOutOurOwn(t *testing.T) {
	var attrs []attr
	for i := range 300 {
		attrs = append(attrs, attr{fmt.Sprintf("a%03d", i), "v"}, attr{fmt.Sprintf("A%03d", i), int64(i)})
	}
	s := aSpan(kindServer, append(attrs, attr{"http.method", "GET"}, attr{"http.status_code", int64(500)})...)
	s.failed, s.statusMessage = true, "broke"
	s.events = []event{{"exception", []attr{{"exception.type", "E"}, {"exception.stacktrace", "at x"}}}}
	resource := []attr{{"service.version", "9"}, {"deployment.environment", "prod"}}
	for k := range resourceKeep {
		resource = append(resource, attr{k, "v"})
	}
	got := mapOne(t, s, resource...)
	got.Meta["host"] = "h" // tracerecv adds it
	for k, want := range map[string]string{"http.status_code": "500", "error.message": "broke", "error.type": "E", "error.stack": "at x", "span.kind": "server"} {
		if got.Meta[k] != want {
			t.Errorf("%s = %q, want %q", k, got.Meta[k], want)
		}
	}
	if got.Meta["env"] != "prod" || got.Meta["version"] != "9" || !got.TopLevel() {
		t.Errorf("lost: env %q version %q entry %v", got.Meta["env"], got.Meta["version"], got.TopLevel())
	}
	if len(got.Meta) > wire.MaxMetaEntries || len(got.Metrics) >= wire.MaxMetricEntries {
		t.Errorf("%d meta, %d metrics: no room for the sampling priority", len(got.Meta), len(got.Metrics))
	}
}

func TestLog_Mapping(t *testing.T) {
	m := newMapper(t)
	at := uint64(now.UnixNano())
	in := []logRecord{
		{time: at, observed: 5, severity: 17, body: "token=hunter2 failed", traceID: tid, spanID: sid, logger: "db",
			attrs: []attr{{"password", "hunter2"}, {"exception.type", "E"}, {"exception.message", "m"}, {"exception.stacktrace", "s"}, {"n", int64(1<<53 + 1)}}},
		{observed: at, body: map[string]any{"a": int64(1)}, traceID: strings.Repeat("0", 32), spanID: strings.Repeat("0", 16), attrs: []attr{{"logger", "mine"}}, logger: "scope"},
		{event: "user.login", severityText: "WARNING"},
	}
	logs, refused := m.logs(batch[logRecord]{[]attr{{"service.name", "shop"}, {"deployment.environment", "Prod"}}, in}, "h1", []string{"env:agent", "team:x"}, now)
	if len(logs) != 3 || len(refused) != 0 {
		t.Fatalf("%v refused %v", logs, refused)
	}
	a, b, c := logs[0], logs[1], logs[2]
	if a.Status != "error" || a.Message != "token=[REDACTED] failed" || a.TraceID != tid || a.SpanID != sid || a.Ts != now.UnixMilli() {
		t.Errorf("%+v", a)
	}
	if fmt.Sprint(a.Attrs) != "map[error.message:m error.stack:s error.type:E logger:db n:9007199254740993 password:[REDACTED]]" {
		t.Errorf("attrs %v", a.Attrs)
	}
	if a.Service != "shop" || a.Host != "h1" || a.Source != source || fmt.Sprint(a.Tags) != "[env:prod team:x]" {
		t.Errorf("%+v", a)
	}
	if b.Message != `{"a":1}` || b.TraceID != "" || b.SpanID != "" || b.Ts != now.UnixMilli() || b.Status != "info" || b.Attrs["logger"] != "mine" {
		t.Errorf("%+v", b)
	}
	if c.Message != "user.login" || c.Status != "warn" || c.Ts != now.UnixMilli() || c.Attrs != nil {
		t.Errorf("%+v", c)
	}
	bad := []logRecord{{time: at, traceID: "abc"}, {time: at + uint64(time.Hour)}}
	if logs, refused := m.logs(batch[logRecord]{nil, bad}, "h", nil, now); len(logs) != 0 || len(refused) != 2 {
		t.Errorf("%v %v", logs, refused)
	}
}

func TestLogStatus(t *testing.T) {
	for n, want := range map[int]string{1: "debug", 5: "debug", 8: "debug", 9: "info", 12: "info", 13: "warn", 16: "warn", 17: "error", 20: "error", 21: "critical", 24: "critical", 0: "info", -1: "info"} {
		if got := logStatus(n, ""); got != want {
			t.Errorf("severity %d: %s, want %s", n, got, want)
		}
	}
	for text, want := range map[string]string{"TRACE": "debug", "Warn": "warn", "ERROR": "error", "fatal": "critical", "err": "error", "CRIT": "critical", "odd": "info"} {
		if got := logStatus(0, text); got != want {
			t.Errorf("text %q: %s, want %s", text, got, want)
		}
	}
	if logStatus(9, "ERROR") != "info" {
		t.Error("the number wins over the text")
	}
}

// Whatever decodes maps without a panic to spans and logs the wire accepts.
func fuzzBody(t *testing.T, m mapper, body []byte, isJSON bool) {
	if batches, _, err := decode(body, isJSON, protoTraces, jsonTraces); err == nil {
		for _, b := range batches {
			chunks, _ := m.spans(b, opts)
			for _, c := range chunks {
				for i := range c {
					if err := wire.ValidateSpan(&c[i], opts); err != nil || len(c[i].Meta) > wire.MaxMetaEntries {
						t.Fatalf("%v: %+v", err, c[i])
					}
				}
			}
		}
	}
	if batches, _, err := decode(body, isJSON, protoLogs, jsonLogs); err == nil {
		for _, b := range batches {
			logs, _ := m.logs(b, "h", nil, now)
			for i := range logs {
				if err := wire.ValidateLog(&logs[i], wire.DecodeOptions{Now: now}); err != nil {
					t.Fatalf("%v: %+v", err, logs[i])
				}
			}
		}
	}
}

// Redaction by key has to see the keys: once an object is text, a quote or a
// nested list inside a secret ends the match early.
func TestSecretsInsideStructuredValues(t *testing.T) {
	secret := func() map[string]any {
		return map[string]any{
			"password": "ab\"SECRET", "customerPhone": "SECRET", "token": []any{"SECRET", "SECRET"},
			"deep": []any{map[string]any{"api_key": int64(1), "note": "token=SECRET"}},
		}
	}
	m := newMapper(t)
	logs, _ := m.logs(batch[logRecord]{nil, []logRecord{{body: secret(), attrs: []attr{{"payload", secret()}}}}}, "h", nil, now)
	s := aSpan(kindInternal, attr{"payload", secret()})
	s.failed, s.statusMessage = true, "password=SECRET"
	for name, got := range map[string]string{"log": fmt.Sprintf("%+v", logs[0]), "span": fmt.Sprintf("%+v", mapOne(t, s))} {
		if strings.Contains(got, "SECRET") || !strings.Contains(got, "customerPhone") {
			t.Errorf("%s: %s", name, got)
		}
	}
}

func TestTokenCountsAreNotSecrets(t *testing.T) {
	got := mapOne(t, aSpan(kindClient, attr{"gen_ai.usage.input_tokens", int64(12)}, attr{"tokens", "abc"}, attr{"access_token", int64(5)}))
	if got.Metrics["gen_ai.usage.input_tokens"] != 12 {
		t.Errorf("the count is gone: %+v", got)
	}
	if got.Meta["tokens"] != "[REDACTED]" || got.Meta["access_token"] != "[REDACTED]" {
		t.Errorf("a secret stayed: %+v", got)
	}
}

func TestURLCredentialsGoAndTheHostStays(t *testing.T) {
	got := mapOne(t, aSpan(kindClient, attr{"http.method", "GET"}, attr{"http.url", "https://user:pw@api.example.com/x?token=a"}))
	if got.Resource != "GET api.example.com" || got.Meta["http.url"] != "https://api.example.com/x" {
		t.Errorf("%q %q", got.Resource, got.Meta["http.url"])
	}
}

// What a request says once is copied onto each of its records.
func TestSharedValuesAreShort(t *testing.T) {
	long := strings.Repeat("é", 30_000)
	resource := []attr{{"host.name", long}, {"container.id", long}, {"deployment.environment", long}, {"service.version", long}}
	size := func(v any) int { return len(fmt.Sprintf("%+v", v)) }
	if got := mapOne(t, aSpan(0), resource...); size(got) > 2000 || !utf8.ValidString(got.Meta["env"]) {
		t.Errorf("a span of %d bytes", size(got))
	}
	m := newMapper(t)
	logs, _ := m.logs(batch[logRecord]{resource, []logRecord{{body: "x", logger: long}}}, "h", nil, now)
	if len(logs) != 1 || size(logs[0]) > 2000 {
		t.Errorf("a log of %d bytes", size(logs))
	}
}

// ozyd would refuse a part holding a message this long, and with it the others.
func TestLog_ALongMessageIsCutNotLost(t *testing.T) {
	m := newMapper(t)
	logs, _ := m.logs(batch[logRecord]{nil, []logRecord{{body: strings.Repeat("x", 6<<20)}}}, "h", nil, now)
	if len(logs) != 1 || len(logs[0].Message) != wire.MaxMessageBytes || logs[0].Attrs["_truncated"] != true {
		t.Errorf("%d logs, attrs %v", len(logs), logs[0].Attrs)
	}
}

// An attribute that happens to be called env must not become the span's env, which
// is a metric tag, or the host.
func TestSpan_AttributesCannotSetWhereItRan(t *testing.T) {
	envs := map[string]bool{}
	for i := range 50 {
		got := mapOne(t, aSpan(kindServer, attr{"env", fmt.Sprint("tenant", i)}, attr{"host", "evil"}, attr{"version", "x"}))
		envs[got.Meta["env"]] = true
		if got.Meta["host"] != "" || got.Meta["version"] != "" || got.Meta["attr.host"] != "evil" {
			t.Fatalf("%v", got.Meta)
		}
	}
	if len(envs) != 1 || !envs[""] {
		t.Errorf("envs: %v", envs)
	}
}

func TestResource_OddEnvironmentsReplaceTheAgentsOwn(t *testing.T) {
	m := newMapper(t)
	for in, want := range map[string]string{
		"prod,eu": "prod_eu", "a\nb": "a_b", strings.Repeat("é", 200): strings.Repeat("é", 96), "Prod": "Prod",
	} {
		resource := []attr{{"deployment.environment", in}, {"service.version", in}}
		logs, _ := m.logs(batch[logRecord]{resource, []logRecord{{body: "x"}}}, "h", []string{"env:dev"}, now)
		if wantTags := []string{"env:" + strings.ToLower(want), "version:" + strings.ToLower(want)}; fmt.Sprint(logs[0].Tags) != fmt.Sprint(wantTags) {
			t.Errorf("%.20q: tags %v", in, logs[0].Tags)
		}
		if got := mapOne(t, aSpan(0), resource...); got.Meta["env"] != want {
			t.Errorf("%.20q: a span's env is %q", in, got.Meta["env"])
		}
	}
}

func TestSpan_ConnectionStringPasswords(t *testing.T) {
	got := mapOne(t, aSpan(kindClient, attr{"db.system", "postgresql"}, attr{"db.connection_string", "postgres://u:hunter2@localhost/db"}))
	if got.Meta["db.connection_string"] != "postgres://[REDACTED]@localhost/db" {
		t.Errorf("%v", got.Meta)
	}
}

func TestTokenCountsInsideObjectsStay(t *testing.T) {
	usage := func() map[string]any {
		return map[string]any{"calls": []any{map[string]any{"input_tokens": int64(12), "access_token": int64(5)}}}
	}
	m := newMapper(t)
	logs, _ := m.logs(batch[logRecord]{nil, []logRecord{{body: usage(), attrs: []attr{{"usage", usage()}}}}}, "h", nil, now)
	const want = `{"calls":[{"access_token":"[REDACTED]","input_tokens":12}]}`
	if logs[0].Message != want || asText(logs[0].Attrs["usage"]) != want {
		t.Errorf("log: %s %v", logs[0].Message, logs[0].Attrs)
	}
	if got := mapOne(t, aSpan(0, attr{"usage", usage()})); got.Meta["usage"] != want {
		t.Errorf("span: %v", got.Meta)
	}
}

func TestResource_SecretsAreRedacted(t *testing.T) {
	resource := []attr{{"service.instance.id", "bob@example.com"}, {"deployment.environment", "token=hunter2"}, {"service.version", "password=hunter2"}}
	m := newMapper(t)
	logs, _ := m.logs(batch[logRecord]{resource, []logRecord{{event: "token=hunter2", logger: "bob@example.com"}}}, "h", nil, now)
	for name, got := range map[string]string{"span": fmt.Sprintf("%+v", mapOne(t, aSpan(0), resource...)), "log": fmt.Sprintf("%+v", logs)} {
		if strings.Contains(got, "hunter2") || strings.Contains(got, "bob") {
			t.Errorf("%s: %s", name, got)
		}
	}
}

// A trace that one of our SDKs decided on keeps that decision across an
// OpenTelemetry service, which passes tracestate on without reading it.
func TestSpan_TheCallersDecisionComesInTracestate(t *testing.T) {
	s := aSpan(kindServer, attr{wire.MetricSamplingPriority, int64(2)})
	s.state = "congo=t61,ozy=p:0"
	if got, ok := mapOne(t, s).Metrics[wire.MetricSamplingPriority]; !ok || got != 0 {
		t.Errorf("priority %v, %v", got, ok)
	}
	s.state = "congo=t61"
	if got, ok := mapOne(t, s).Metrics[wire.MetricSamplingPriority]; ok {
		t.Errorf("priority %v came from an attribute", got)
	}
}
