package otlp

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"time"

	"github.com/tuvo1106/ozymandias/internal/agent/aggregator"
	"github.com/tuvo1106/ozymandias/internal/agent/logpipeline"
	"github.com/tuvo1106/ozymandias/internal/agent/tracerecv"
	"github.com/tuvo1106/ozymandias/internal/clock"
	"github.com/tuvo1106/ozymandias/internal/protowire"
	"github.com/tuvo1106/ozymandias/internal/selfmetrics"
	"github.com/tuvo1106/ozymandias/pkg/wire"
)

const (
	typeProto = "application/x-protobuf"
	typeJSON  = "application/json"
)

// SpanSink takes mapped spans (tracerecv.Handler).
type SpanSink interface {
	AcceptUnsampled(chunks [][]wire.Span, rejected int, now time.Time) int
}

// LogSink delivers logs to ozyd before it returns, and says how many ozyd refused
// (forwarder.LogSink).
type LogSink interface {
	Deliver(ctx context.Context, logs []wire.Log) (refused int, err error)
}

// MetricSink takes mapped data points (aggregator.Aggregator).
type MetricSink interface {
	Add(s aggregator.Sample, now time.Time)
}

// Options configure a Handler.
type Options struct {
	Spans   SpanSink
	Logs    LogSink
	Metrics MetricSink
	// Host and Tags are the agent's own, added to logs. Spans get theirs in Spans.
	Host string
	Tags []string
	// MaxBody bounds a body, compressed and not; default tracerecv.DefaultMaxBody.
	MaxBody int64
	// MaxConcurrent requests per signal; default tracerecv.DefaultMaxConcurrent.
	// Per signal, because a log request waits for ozyd and must not hold up traces.
	MaxConcurrent int
	Clock         clock.Clock
	Registry      *selfmetrics.Registry
	Logger        *slog.Logger
}

// Handler serves POST /v1/traces and /v1/logs in OTLP/HTTP, protobuf and JSON, and
// /v1/metrics in JSON.
type Handler struct {
	opts Options
	mapper
	mux     *http.ServeMux
	streams *streams

	pointsIn, pointsRejected, logsIn, logsRejected, busy, badBody *selfmetrics.Counter
}

// New returns a Handler.
func New(opts Options) (*Handler, error) {
	if opts.MaxBody <= 0 {
		opts.MaxBody = tracerecv.DefaultMaxBody
	}
	if opts.MaxConcurrent <= 0 {
		opts.MaxConcurrent = tracerecv.DefaultMaxConcurrent
	}
	if opts.Clock == nil {
		opts.Clock = clock.Real()
	}
	if opts.Registry == nil {
		opts.Registry = selfmetrics.NewRegistry()
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	redact, err := logpipeline.NewRedactor(logpipeline.RedactConfig{}, nil)
	if err != nil {
		return nil, err
	}
	r := opts.Registry
	h := &Handler{
		opts: opts, mapper: mapper{redact}, mux: http.NewServeMux(), streams: newStreams(opts.Clock.Now()),
		pointsIn:       r.Counter("ozy.agent.otlp.points_received"),
		pointsRejected: r.Counter("ozy.agent.otlp.points_rejected"),
		logsIn:         r.Counter("ozy.agent.otlp.logs_received"),
		logsRejected:   r.Counter("ozy.agent.otlp.logs_rejected"),
		busy:           r.Counter("ozy.agent.otlp.requests_busy"),
		badBody:        r.Counter("ozy.agent.otlp.requests_invalid"),
	}
	h.mux.Handle("POST /v1/traces", h.signal("rejectedSpans", h.traces))
	h.mux.Handle("POST /v1/logs", h.signal("rejectedLogRecords", h.logRecords))
	h.mux.Handle("POST /v1/metrics", h.signal("rejectedDataPoints", h.points))
	return h, nil
}

// ServeHTTP implements http.Handler.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.mux.ServeHTTP(w, r) }

// failure is an answer other than 200.
type failure struct {
	status int
	msg    string
}

func (f *failure) Error() string { return f.msg }

// consume handles a decoded body. It returns how many records it refused and why
// the first was.
type consume func(ctx context.Context, body []byte, isJSON bool) (rejected int, reason string, err error)

// signal wraps what both endpoints share: a slot, reading the body, and answering
// in the encoding that was asked in.
func (h *Handler) signal(rejectedField string, do consume) http.Handler {
	slots := make(chan struct{}, h.opts.MaxConcurrent)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if kind != typeProto && kind != typeJSON {
			h.badBody.Inc()
			http.Error(w, "want Content-Type "+typeProto+" or "+typeJSON, http.StatusUnsupportedMediaType)
			return
		}
		isJSON := kind == typeJSON
		w.Header().Set("Content-Type", kind)
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			h.busy.Inc()
			fail(w, isJSON, &failure{http.StatusTooManyRequests, "the agent is busy"})
			return
		}
		body, err := h.read(w, r)
		var rejected int
		var reason string
		if err == nil {
			rejected, reason, err = do(r.Context(), body, isJSON)
		}
		if err != nil {
			f := classify(err)
			if f.status < 500 {
				h.badBody.Inc()
			}
			fail(w, isJSON, f)
			return
		}
		if rejected > 0 {
			h.opts.Logger.Debug("otlp: records refused", "path", r.URL.Path, "count", rejected, "first", reason)
		}
		_, _ = w.Write(partialSuccess(isJSON, rejectedField, rejected, reason))
	})
}

func (h *Handler) read(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	var body io.Reader = http.MaxBytesReader(w, r.Body, h.opts.MaxBody)
	switch enc := r.Header.Get("Content-Encoding"); enc {
	case "", "identity":
	case "gzip":
		zr, err := gzip.NewReader(body)
		if err != nil {
			return nil, fmt.Errorf("bad gzip body: %w", err)
		}
		defer func() { _ = zr.Close() }()
		body = io.LimitReader(zr, h.opts.MaxBody+1)
	default:
		return nil, &failure{http.StatusUnsupportedMediaType, "want Content-Encoding gzip or none"}
	}
	b, err := io.ReadAll(body)
	if err != nil {
		return nil, fmt.Errorf("reading body: %w", err)
	}
	if int64(len(b)) > h.opts.MaxBody {
		return nil, fmt.Errorf("%w: body is over %d bytes", errTooLarge, h.opts.MaxBody)
	}
	return b, nil
}

func (h *Handler) traces(_ context.Context, body []byte, isJSON bool) (int, string, error) {
	batches, bad, err := decode(body, isJSON, protoTraces, jsonTraces)
	if err != nil {
		return 0, "", err
	}
	now := h.opts.Clock.Now()
	var chunks [][]wire.Span
	reasons := unreadable(bad)
	for _, b := range batches {
		c, refused := h.spans(b, wire.DecodeOptions{Now: now, MaxAge: tracerecv.MaxAge})
		chunks, reasons = append(chunks, c...), append(reasons, refused...)
	}
	h.opts.Spans.AcceptUnsampled(chunks, len(reasons), now)
	return summary(reasons)
}

func (h *Handler) points(_ context.Context, body []byte, isJSON bool) (int, string, error) {
	if !isJSON {
		return 0, "", &failure{http.StatusUnsupportedMediaType, "metrics are taken as JSON only: set OTEL_EXPORTER_OTLP_METRICS_PROTOCOL=http/json, or use statsd or OpenMetrics"}
	}
	batches, bad, err := jsonMetrics(body)
	if err != nil {
		return 0, "", err
	}
	now := h.opts.Clock.Now()
	reasons, total := unreadable(bad), bad
	for _, b := range batches {
		samples, refused := h.metrics(b, h.streams, now)
		for _, s := range samples {
			h.opts.Metrics.Add(s, now)
		}
		total += len(b.records)
		reasons = append(reasons, refused...)
	}
	h.pointsIn.Add(int64(total - len(reasons)))
	h.pointsRejected.Add(int64(len(reasons)))
	return summary(reasons)
}

func (h *Handler) logRecords(ctx context.Context, body []byte, isJSON bool) (int, string, error) {
	batches, bad, err := decode(body, isJSON, protoLogs, jsonLogs)
	if err != nil {
		return 0, "", err
	}
	now := h.opts.Clock.Now()
	var logs []wire.Log
	reasons := unreadable(bad)
	for _, b := range batches {
		l, refused := h.logs(b, h.opts.Host, h.opts.Tags, now)
		logs, reasons = append(logs, l...), append(reasons, refused...)
	}
	for len(logs) > 0 {
		var part []wire.Log
		part, logs = nextPart(logs)
		refused, err := h.opts.Logs.Deliver(ctx, part)
		if err != nil {
			h.opts.Logger.Warn("otlp: logs not delivered; the sender is told to retry", "logs", len(part)+len(logs), "err", err)
			return 0, "", &failure{http.StatusServiceUnavailable, "ozyd did not take the logs; send them again"}
		}
		for range refused {
			reasons = append(reasons, "refused by ozyd; the agent's log says why")
		}
		h.logsIn.Add(int64(len(part) - refused))
	}
	h.logsRejected.Add(int64(len(reasons)))
	return summary(reasons)
}

// maxPartBytes is well under ozyd's limit on a compressed body, which refuses the
// whole part, so that logs that do not compress still fit.
const maxPartBytes = wire.MaxBodyBytes / 2

// nextPart splits off as many logs as one request to ozyd may carry.
func nextPart(logs []wire.Log) (part, rest []wire.Log) {
	size := 0
	for i := range logs {
		n := len(logs[i].Message)
		if attrs, err := json.Marshal(logs[i].Attrs); err == nil {
			n += len(attrs)
		}
		if size += n; i > 0 && (size > maxPartBytes || i == wire.MaxLogsPerRequest) {
			return logs[:i], logs[i:]
		}
	}
	return logs, nil
}

func decode[T any](body []byte, isJSON bool, proto func([]byte) ([]batch[T], error), js func([]byte) ([]batch[T], int, error)) ([]batch[T], int, error) {
	if isJSON {
		return js(body)
	}
	b, err := proto(body)
	return b, 0, err
}

// unreadable is a reason for each JSON record that did not decode.
func unreadable(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = "record is not valid OTLP/JSON"
	}
	return out
}

func summary(reasons []string) (int, string, error) {
	if len(reasons) == 0 {
		return 0, "", nil
	}
	return len(reasons), reasons[0], nil
}

// classify says how to answer err. Only 429 and 503 make a sender try again.
func classify(err error) *failure {
	var f *failure
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &f):
		return f
	case errors.As(err, &tooBig), errors.Is(err, errTooLarge):
		return &failure{http.StatusRequestEntityTooLarge, err.Error()}
	}
	return &failure{http.StatusBadRequest, err.Error()}
}

// fail answers with a google.rpc.Status, which OTLP requires of every error and
// OpenTelemetry Ruby decodes to log the message.
func fail(w http.ResponseWriter, isJSON bool, f *failure) {
	const invalidArgument, unavailable = 3, 14
	code := invalidArgument
	if f.status == http.StatusTooManyRequests || f.status == http.StatusServiceUnavailable {
		code = unavailable
		w.Header().Set("Retry-After", "1")
	}
	w.WriteHeader(f.status)
	if isJSON {
		_ = json.NewEncoder(w).Encode(map[string]any{"code": code, "message": f.msg})
		return
	}
	_, _ = w.Write(protowire.AppendBytes(protowire.AppendUint(nil, 1, uint64(code)), 2, f.msg))
}

// partialSuccess is the body of a 200: empty when everything was taken.
func partialSuccess(isJSON bool, rejectedField string, rejected int, reason string) []byte {
	if isJSON {
		if rejected == 0 {
			return []byte("{}")
		}
		b, _ := json.Marshal(map[string]any{"partialSuccess": map[string]any{
			rejectedField: strconv.Itoa(rejected), "errorMessage": reason,
		}})
		return b
	}
	if rejected == 0 {
		return nil
	}
	return protowire.AppendBytes(nil, 1, protowire.AppendBytes(protowire.AppendUint(nil, 1, uint64(rejected)), 2, reason))
}
