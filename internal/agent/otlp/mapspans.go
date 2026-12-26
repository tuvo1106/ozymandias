package otlp

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/tuvo1106/ozymandias/internal/agent/logpipeline"
	"github.com/tuvo1106/ozymandias/pkg/wire"
)

// unknownService is the name the OpenTelemetry specification gives a process
// that did not say what it is.
const unknownService = "unknown_service"

// resourceKeep is the resource attributes copied onto every span. The rest
// (process ids, command lines, SDK versions) would be repeated on each one, and
// a command line can hold a secret.
var resourceKeep = map[string]bool{
	"service.namespace": true, "service.instance.id": true, "host.name": true,
	"container.id": true, "k8s.pod.name": true, "telemetry.sdk.language": true,
}

// mapper turns decoded records into wire types. It holds no state per request.
type mapper struct{ redact *logpipeline.Redactor }

// attributes is one record's attributes by key. The last of a repeated key wins.
type attributes map[string]any

func newAttributes(in []attr) attributes { return object(in) }

// take returns the first of keys that is set, as text, and removes them all:
// the conventions renamed many attributes, and some SDKs send both names.
func (a attributes) take(keys ...string) string {
	out := ""
	for _, k := range keys {
		if out == "" {
			out = asText(a[k])
		}
		delete(a, k)
	}
	return out
}

// asText is a value as a string: itself, or JSON for a list or an object.
func asText(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	case bool, int64, float64:
		return fmt.Sprint(v)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

// process is what a resource says about the sender.
type process struct {
	service, env, version string
	kept                  map[string]string
}

func readResource(in []attr) process {
	a := newAttributes(in)
	p := process{
		service: a.take("service.name"),
		env:     a.take("deployment.environment.name", "deployment.environment"),
		version: a.take("service.version"),
		kept:    map[string]string{},
	}
	if p.service == "" {
		p.service = unknownService
	}
	for k, v := range a {
		if resourceKeep[k] {
			p.kept[k] = asText(v)
		}
	}
	return p
}

// spans maps one resource's spans, grouped into chunks by trace. Spans that fail
// validation are left out and described in the second result.
func (m *mapper) spans(b batch[span], opts wire.DecodeOptions) ([][]wire.Span, []string) {
	p := readResource(b.resource)
	here := make(map[string]bool, len(b.records))
	for i := range b.records {
		here[b.records[i].traceID+b.records[i].spanID] = true
	}
	var chunks [][]wire.Span
	var refused []string
	index := map[string]int{}
	for i := range b.records {
		s := &b.records[i]
		sp := m.span(s, p, entrySpan(s, here))
		if err := wire.ValidateSpan(&sp, opts); err != nil {
			refused = append(refused, err.Error())
			continue
		}
		wire.NormalizeSpan(&sp)
		c, ok := index[sp.TraceID]
		if !ok || len(chunks[c]) >= wire.MaxSpansPerChunk {
			c = len(chunks)
			index[sp.TraceID] = c
			chunks = append(chunks, nil)
		}
		chunks[c] = append(chunks[c], sp)
	}
	return chunks, refused
}

// entrySpan reports whether s is where work enters its service, which is what
// request statistics count. The sender knows whether the parent is remote, and
// newer SDKs say so. Otherwise: a parent in the same request belongs to the same
// process, and of the spans whose parent is not here, only a server or consumer
// span can have a remote one. The rest had their parent sent in another batch.
func entrySpan(s *span, here map[string]bool) bool {
	switch {
	case parent(s) == "":
		return true
	case s.flags&flagHasIsRemote != 0:
		return s.flags&flagIsRemote != 0
	case here[s.traceID+s.parentID]:
		return false
	}
	return s.kind == kindServer || s.kind == kindConsumer
}

// parent is the parent's id, or "" for a root: some senders write a root's as zeros.
func parent(s *span) string {
	if strings.Trim(s.parentID, "0") == "" {
		return ""
	}
	return s.parentID
}

func (m *mapper) span(s *span, p process, entry bool) wire.Span {
	a := newAttributes(s.attrs)
	sp := wire.Span{
		TraceID: s.traceID, SpanID: s.spanID, ParentID: parent(s), Service: p.service,
		Start: int64(s.start / 1000), Duration: int64(s.end/1000) - int64(s.start/1000),
		Meta: map[string]string{}, Metrics: map[string]float64{},
	}
	if s.end >= s.start {
		sp.Duration = int64((s.end - s.start) / 1000)
	}
	set := func(k, v string) {
		if v != "" {
			sp.Meta[k] = v
		}
	}
	m.operation(&sp, s, a, set)
	if s.failed {
		sp.Error = 1
		set("error.message", s.statusMessage)
	}
	set("error.type", a.take("error.type"))
	for _, e := range s.events {
		if e.name != "exception" {
			continue
		}
		ex := newAttributes(e.attrs)
		set("error.type", ex.take("exception.type"))
		set("error.message", ex.take("exception.message"))
		set("error.stack", ex.take("exception.stacktrace"))
	}
	for k, v := range a {
		switch v := v.(type) {
		case int64:
			if exact(v) {
				sp.Metrics[k] = float64(v)
				continue
			}
			sp.Meta[k] = strconv.FormatInt(v, 10)
		case float64:
			sp.Metrics[k] = v
		default:
			set(k, asText(v))
		}
	}
	// The markers are the agent's to set: a sender's own _top_level would double
	// count its requests.
	for _, k := range []string{wire.MetricSamplingPriority, wire.MetricTopLevel, wire.MetricMeasured} {
		delete(sp.Metrics, k)
	}
	for k, v := range sp.Meta {
		if m.redact.SensitiveKey(k) {
			sp.Meta[k] = logpipeline.Redacted
		} else {
			sp.Meta[k], _ = m.redact.String(v)
		}
	}
	for k := range sp.Metrics {
		if m.redact.SensitiveKey(k) {
			delete(sp.Metrics, k)
			sp.Meta[k] = logpipeline.Redacted
		}
	}
	sp.Resource, _ = m.redact.String(sp.Resource)
	trim(sp.Meta, wire.MaxMetaEntries-ownKeys)
	trim(sp.Metrics, wire.MaxMetricEntries-2)
	if entry {
		sp.Metrics[wire.MetricTopLevel] = 1
	}
	for k, v := range p.kept {
		set(k, v)
	}
	set("env", p.env)
	set("version", p.version)
	return sp
}

// ownKeys is more than the number of attributes the agent adds to a span.
const ownKeys = 12

// trim removes entries past max, in key order so that it is the same ones every
// time. It runs before the agent's own attributes are added, because the wire
// limit cuts in key order too and must not cut env.
func trim[V any](m map[string]V, max int) {
	if len(m) <= max {
		return
	}
	for _, k := range slices.Sorted(maps.Keys(m))[max:] {
		delete(m, k)
	}
}

// operation sets the name, resource, type and the fields that go with the kind of
// work a span did, taking the attributes it uses out of a.
func (m *mapper) operation(sp *wire.Span, s *span, a attributes, set func(k, v string)) {
	set("span.kind", kindNames[s.kind])
	method := httpMethod(a.take("http.request.method", "http.method"))
	route := a.take("http.route")
	set("http.method", method)
	set("http.route", route)
	set("http.status_code", a.take("http.response.status_code", "http.status_code"))
	path := a.take("url.path", "http.target")
	full := a.take("url.full", "http.url")
	a.take("url.query")
	address, host := cleanURL(full)
	if address == "" {
		address, _, _ = strings.Cut(path, "?")
	}
	set("http.url", address)
	if host == "" {
		host = asText(firstOf(a, "server.address", "net.peer.name"))
	}

	database := a.take("db.system.name", "db.system")
	set("db.system", database)
	set("db.name", a.take("db.namespace", "db.name"))
	statement := a.take("db.query.text", "db.statement")
	messaging := a.take("messaging.system")
	set("messaging.system", messaging)
	set("queue.name", a.take("messaging.destination.name", "messaging.destination"))
	set("job.id", a.take("messaging.message.id", "messaging.message_id"))
	rpc := asText(a["rpc.system"]) != "" || asText(a["rpc.system.name"]) != ""

	sp.Resource, sp.Type = s.name, wire.SpanTypeCustom
	switch {
	case s.kind == kindServer && method != "":
		sp.Name, sp.Type = "http.request", wire.SpanTypeWeb
		if route != "" {
			sp.Resource = method + " " + route
		}
	case s.kind == kindServer && rpc:
		sp.Name, sp.Type = "rpc.server", wire.SpanTypeWeb
	case s.kind == kindServer:
		sp.Name, sp.Type = "server.request", wire.SpanTypeWeb
	case s.kind == kindConsumer:
		sp.Name, sp.Type = queueName(messaging)+".job", wire.SpanTypeWorker
		if job := asText(firstOf(a, "messaging.sidekiq.job_class", "celery.task_name")); job != "" {
			sp.Resource = job
		}
	case s.kind == kindProducer:
		sp.Name, sp.Type = queueName(messaging)+".enqueue", wire.SpanTypeQueue
	case caches[database]:
		// The statement is not kept: a cache's holds keys and the values themselves.
		sp.Name, sp.Type = database+".command", wire.SpanTypeCache
		if command, _, _ := strings.Cut(statement, " "); command != "" {
			sp.Resource = strings.ToUpper(command)
		}
	case database != "":
		sp.Name, sp.Type = "db.query", wire.SpanTypeDB
		if n := databases[database]; n != "" {
			sp.Name = n + ".query"
		}
		if statement != "" {
			sp.Resource = statement
		}
	case s.kind == kindClient && method != "":
		sp.Name, sp.Type = "http.client", wire.SpanTypeHTTP
		if host != "" {
			sp.Resource = method + " " + host
		}
	case s.kind == kindClient && rpc:
		sp.Name, sp.Type = "rpc.client", wire.SpanTypeHTTP
	case s.kind == kindClient:
		sp.Name = "client.request"
	default:
		sp.Name = "internal"
	}
	if sp.Resource == "" {
		sp.Resource = sp.Name
	}
}

var kindNames = map[int]string{
	kindInternal: "internal", kindServer: "server", kindClient: "client", kindProducer: "producer", kindConsumer: "consumer",
}

// The systems whose name goes into a span's name. A name becomes a metric's
// (trace.<name>.hits), so a system not listed gets a common one.
var (
	databases = map[string]string{
		"postgresql": "postgres", "mysql": "mysql", "mariadb": "mysql", "sqlite": "sqlite", "mongodb": "mongodb",
		"mssql": "mssql", "microsoft.sql_server": "mssql", "oracle": "oracle", "oracle.db": "oracle",
		"cassandra": "cassandra", "elasticsearch": "elasticsearch", "dynamodb": "dynamodb", "aws.dynamodb": "dynamodb",
	}
	caches = map[string]bool{"redis": true, "memcached": true, "valkey": true}
	queues = map[string]string{
		"sidekiq": "sidekiq", "celery": "celery", "kafka": "kafka", "rabbitmq": "rabbitmq", "aws_sqs": "sqs",
		"active_job": "active_job", "activejob": "active_job", "resque": "resque", "bullmq": "bullmq", "nats": "nats",
	}
)

func queueName(system string) string {
	if n := queues[system]; n != "" {
		return n
	}
	return "queue"
}

// httpMethod is m if it is a method, "OTHER" if not: it becomes part of a
// resource, and a scanner sends whatever it likes.
func httpMethod(m string) string {
	switch m = strings.ToUpper(m); m {
	case "", "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS", "CONNECT", "TRACE", "QUERY":
		return m
	}
	return "OTHER"
}

// cleanURL returns raw without its credentials, query and fragment, which carry
// secrets and ids, and its host. One that does not parse gives nothing.
func cleanURL(raw string) (clean, host string) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", ""
	}
	return (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path}).String(), u.Hostname()
}

func firstOf(a attributes, keys ...string) any {
	for _, k := range keys {
		if v, ok := a[k]; ok {
			return v
		}
	}
	return nil
}

// exactInt is the largest integer a float64, and so a span metric, holds exactly.
const exactInt = 1 << 53

// exact reports whether v survives becoming a float64. It compares integers: v as
// a float64 would already be rounded.
func exact(v int64) bool { return -exactInt <= v && v <= exactInt }
