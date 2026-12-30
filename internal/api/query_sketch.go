package api

import (
	"net/http"

	"github.com/tuvo1106/ozymandias/internal/httpserve"
	"github.com/tuvo1106/ozymandias/internal/query/metricql/eval"
)

// querySketch handles GET and POST /api/v1/query/sketch: a metric's distribution per bucket.
// It takes the same queries and windows as /api/v1/query, and has its own response because a
// distribution is not a series of numbers.
func (m *Metrics) querySketch(w http.ResponseWriter, r *http.Request) {
	req, text, warnings, ok := m.readQuery(w, r)
	if !ok {
		return
	}
	res, err := m.eval.Distribution(r.Context(), req)
	if err != nil {
		m.failQuery(w, r, "distribution", text, err)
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
	}{"ok", req.Expr.String(), res}); err != nil {
		m.Logger.Error("a distribution could not be encoded", "query", text, "err", err)
	}
}
