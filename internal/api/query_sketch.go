package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/tuvo1106/ozymandias/internal/httpserve"
	"github.com/tuvo1106/ozymandias/internal/query/metricql"
	"github.com/tuvo1106/ozymandias/internal/query/metricql/eval"
)

// querySketch handles GET and POST /api/v1/query/sketch: a metric's distribution per bucket.
// It takes the same queries and windows as /api/v1/query, and has its own response because a
// distribution is not a series of numbers.
func (m *Metrics) querySketch(w http.ResponseWriter, r *http.Request) {
	req, err := m.readQueryRequest(w, r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	from, to := req.window(m.Clock.Now().Unix())
	text, warnings, err := req.expression()
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	expr, err := metricql.Parse(text)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	res, err := m.eval.Distribution(r.Context(), eval.Request{
		Expr:     expr,
		From:     from,
		To:       to,
		Interval: req.Interval,
		Vars:     req.Vars,
	})
	switch {
	case errors.Is(err, context.Canceled) && r.Context().Err() != nil:
		m.Logger.Debug("distribution abandoned by the client", "query", text)
		writeError(w, statusClientClosedRequest, errors.New("the client closed the request"))
		return
	case errors.Is(err, eval.ErrNoSketchStore), errors.Is(err, eval.ErrSketchesDisagree):
		m.Logger.Error("distribution cannot be answered by this server", "query", text, "err", err)
		writeError(w, http.StatusServiceUnavailable, err)
		return
	case err != nil:
		status := statusFor(err)
		if status == http.StatusInternalServerError {
			m.Logger.Error("distribution failed", "query", text, "err", err)
			writeError(w, status, errors.New("the query could not be answered"))
			return
		}
		writeError(w, status, err)
		return
	}
	if res.Warnings = append(warnings, res.Warnings...); res.Warnings == nil {
		res.Warnings = []string{}
	}
	if res.Series == nil {
		res.Series = []eval.DistSeries{}
	}
	// A stored value may not encode, and the log must say which.
	if err := httpserve.WriteJSON(w, http.StatusOK, struct {
		Status string `json:"status"`
		Query  string `json:"query"`
		eval.Distribution
	}{"ok", expr.String(), res}); err != nil {
		m.Logger.Error("a distribution could not be encoded", "query", text, "err", err)
	}
}
