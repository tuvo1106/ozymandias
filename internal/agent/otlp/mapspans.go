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

// clean redacts a value. A list or an object must be cleaned before it is made
// into text: the rules that go by key need the keys.
func (m *mapper) clean(v any) any {
	a := attributes{"": v}
	m.cleanAll(a)
	return a[""]
}

// cleanAll redacts a record's attributes in place. A number under a key ending in
// "tokens" is how many there were, not one of them, and is left alone.
func (m *mapper) cleanAll(a attributes) {
	var restore []func()
	tokenCounts(map[string]any(a), &restore)
	m.redact.Attrs(a)
	for _, f := range restore {
		f()
	}
}

// tokenCounts collects what puts back every token count in v, at any depth.
func tokenCounts(v any, restore *[]func()) {
	switch v := v.(type) {
	case []any:
		for _, e := range v {
			tokenCounts(e, restore)
		}
	case map[string]any:
		for k, e := range v {
			switch e.(type) {
			case int64, float64:
				if strings.HasSuffix(strings.ToLower(k), "tokens") {
					*restore = append(*restore, func() { v[k] = e })
				}
			default:
				tokenCounts(e, restore)
			}
		}
	}
}

// firstPart cuts a shared value before it is redacted for every record. It leaves far
// more than shared keeps, so that no secret is cut in half and missed.
func firstPart(s string) string {
	if len(s) <= 10*wire.MaxLabelLen {
		return s
	}
	return strings.ToValidUTF8(s[:10*wire.MaxLabelLen], "")
}

// shared cuts a value that is sent once and copied onto every record of a request,
// where its length would be multiplied by their number.
func shared(s string) string {
	if len(s) <= wire.MaxLabelLen {
		return s
	}
	return strings.ToValidUTF8(s[:wire.MaxLabelLen], "")
}

// tagText makes a value fit the tag it becomes on logs. Spans get the same text, so
// that the two agree.
func tagText(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == ',' || r < ' ' {
			return '_'
		}
		return r
	}, s)
	const room = wire.MaxTagLen - len("version:")
	if len(s) > room {
		s = strings.ToValidUTF8(s[:room], "")
	}
	return s
}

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

func (m *mapper) readResource(in []attr) process {
	a := newAttributes(in)
	service := a.take("service.name")
	m.cleanAll(a)
	p := process{
		service: service,
		env:     tagText(a.take("deployment.environment.name", "deployment.environment")),
		version: tagText(a.take("service.version")),
		kept:    map[string]string{},
	}
	if p.service == "" {
		p.service = unknownService
	}
	for k, v := range a {
		if resourceKeep[k] {
			p.kept[k] = shared(asText(v))
		}
	}
	return p
}

// spans maps one resource's spans, grouped into chunks by trace. Spans that fail
// validation are left out and described in the second result.
func (m *mapper) spans(b batch[span], opts wire.DecodeOptions) ([][]wire.Span, []string) {
	p := m.readResource(b.resource)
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
	// Before redaction, which reads "password@host" in a URL as an email address and
	// takes the host with it.
	for _, k := range []string{"url.full", "http.url"} {
		if raw, ok := a[k].(string); ok {
			a[k], _ = cleanURL(raw)
		}
	}
	m.cleanAll(a)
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
		message, _ := m.redact.String(s.statusMessage)
		set("error.message", message)
	}
	set("error.type", a.take("error.type"))
	for _, e := range s.events {
		if e.name != "exception" {
			continue
		}
		ex := newAttributes(e.attrs)
		m.cleanAll(ex)
		set("error.type", ex.take("exception.type"))
		set("error.message", ex.take("exception.message"))
		set("error.stack", ex.take("exception.stacktrace"))
	}
	m.leftovers(&sp, a)
	if entry {
		sp.Metrics[wire.MetricTopLevel] = 1
	}
	if priority, ok := wire.TracestatePriority(s.state); ok {
		sp.Metrics[wire.MetricSamplingPriority] = float64(priority)
	}
	sp.Resource, _ = m.redact.String(sp.Resource)
	for k, v := range p.kept {
		set(k, v)
	}
	set("env", p.env)
	set("version", p.version)
	return sp
}

// resourceFields is the most that a resource and the agent add to a span's meta:
// resourceKeep, env, version and host.
const resourceFields = 9

// leftovers adds the attributes that no field above took: numbers to the metrics,
// the rest to meta. The sender's surplus is dropped here, because the wire limit
// cuts in key order and would take the agent's own fields as readily.
func (m *mapper) leftovers(sp *wire.Span, a attributes) {
	meta := map[string]string{}
	for k, v := range a {
		if _, taken := sp.Meta[k]; taken {
			continue
		}
		// These say where a span ran, and env is a metric tag: an attribute that
		// happens to have the name must not set them.
		if k == "env" || k == "host" || k == "version" {
			k = "attr." + k
		}
		switch v := v.(type) {
		case int64:
			if !exact(v) {
				meta[k] = strconv.FormatInt(v, 10)
				continue
			}
			sp.Metrics[k] = float64(v)
		case float64:
			sp.Metrics[k] = v
		default:
			if text := asText(v); text != "" {
				meta[k] = text
			}
		}
	}
	// The markers are the agent's to set: a sender's own _top_level would double
	// count its requests.
	for _, k := range []string{wire.MetricSamplingPriority, wire.MetricTopLevel, wire.MetricMeasured} {
		delete(sp.Metrics, k)
	}
	trim(sp.Metrics, wire.MaxMetricEntries-2)
	trim(meta, wire.MaxMetaEntries-len(sp.Meta)-resourceFields)
	maps.Copy(sp.Meta, meta)
}

// trim removes entries past max, in key order so that it is the same ones every
// time.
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
	// The Celery instrumentation names no system.
	if _, ok := a["celery.action"]; ok && messaging == "" {
		messaging = "celery"
	}
	set("messaging.system", messaging)
	set("queue.name", a.take("messaging.destination.name", "messaging.destination"))
	set("job.id", a.take("messaging.message.id", "messaging.message_id"))
	rpc := asText(a["rpc.system"]) != "" || asText(a["rpc.system.name"]) != ""

	sp.Resource, sp.Type = s.name, wire.SpanTypeCustom
	switch {
	case s.kind == kindServer && method != "":
		sp.Name, sp.Type = "http.request", wire.SpanTypeWeb
		switch {
		case route != "":
			sp.Resource = method + " " + route
		case address != "":
			// Not the span's name: some senders put the path in it, ids and all.
			if u, err := url.Parse(address); err == nil {
				sp.Resource = method + " " + wire.NormalizePath(u.Path)
			}
		}
	case s.kind == kindServer && rpc:
		sp.Name, sp.Type = "rpc.server", wire.SpanTypeWeb
	case s.kind == kindServer:
		sp.Name, sp.Type = "server.request", wire.SpanTypeWeb
	case s.kind == kindConsumer:
		sp.Name, sp.Type = queueName(messaging)+".job", wire.SpanTypeWorker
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
	if s.kind == kindConsumer || s.kind == kindProducer {
		if job := asText(firstOf(a, "messaging.sidekiq.job_class", "celery.task_name")); job != "" {
			sp.Resource = job
		}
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
