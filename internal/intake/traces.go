package intake

import (
	"context"
	"errors"
	"net/http"

	"github.com/tuvo1106/ozymandias/internal/auth"
	"github.com/tuvo1106/ozymandias/internal/httpserve"
	"github.com/tuvo1106/ozymandias/pkg/wire"
)

// SpanStore is where accepted spans go (implemented by internal/tracestore).
// Append returns nil only once the spans are durable.
type SpanStore interface {
	Append(ctx context.Context, spans []wire.Span) error
}

// traces handles POST /v1/traces (§F). It does not trust the agent's normalizing: anything can post
// here. After a store error the whole batch is resent, so the store's writes are idempotent.
func (in *Intake) traces(w http.ResponseWriter, r *http.Request) {
	if in.queued() && in.shedding(w, TopicTraces) {
		return
	}
	data, err := readBody(w, r)
	if errors.Is(err, errTooLarge) {
		httpserve.WriteError(w, http.StatusRequestEntityTooLarge, err.Error())
		return
	}
	if err != nil {
		httpserve.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if in.opts.Traces == nil {
		httpserve.WriteError(w, http.StatusServiceUnavailable, "this server has no trace store")
		return
	}
	p, rejects, err := wire.DecodeSpans(data, wire.DecodeOptions{Now: in.opts.Clock.Now()})
	if err != nil {
		httpserve.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if auth.DeniedSpans(w, r, len(p.Spans)) {
		return
	}
	for i := range p.Spans {
		sp := &p.Spans[i]
		if sp.Meta == nil {
			sp.Meta = map[string]string{}
		}
		if sp.Meta["env"] == "" && p.Env != "" {
			sp.Meta["env"] = p.Env
		}
		if sp.Meta["host"] == "" && p.Host != "" {
			sp.Meta["host"] = p.Host
		}
	}
	errs := make([]string, 0, min(len(rejects), wire.MaxResponseErrors))
	for i, rj := range rejects {
		if i == wire.MaxResponseErrors {
			break
		}
		errs = append(errs, rj.String())
	}
	if in.queued() {
		if len(p.Spans) > 0 && !in.enqueue(w, r, TopicTraces, p.Spans) {
			return
		}
		in.spansAccepted.Add(int64(len(p.Spans)))
		in.spansRejected.Add(int64(len(rejects)))
		_ = httpserve.WriteJSON(w, http.StatusAccepted, wire.IntakeResponse{Status: "ok", Accepted: len(p.Spans), Rejected: len(rejects), Errors: errs})
		return
	}
	if len(p.Spans) > 0 {
		if err := in.opts.Traces.Append(r.Context(), p.Spans); err != nil {
			in.opts.Logger.Error("intake: storing spans", "err", err, "spans", len(p.Spans))
			httpserve.WriteError(w, http.StatusServiceUnavailable, "storing spans: "+err.Error())
			return
		}
	}
	in.spansAccepted.Add(int64(len(p.Spans)))
	in.spansRejected.Add(int64(len(rejects)))
	_ = httpserve.WriteJSON(w, http.StatusAccepted, wire.IntakeResponse{Status: "ok", Accepted: len(p.Spans), Rejected: len(rejects), Errors: errs})
}
