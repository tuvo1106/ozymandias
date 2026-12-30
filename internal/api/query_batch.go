package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/tuvo1106/ozymandias/internal/query/metricql"
	"github.com/tuvo1106/ozymandias/internal/query/metricql/eval"
)

// maxBatchBodyBytes bounds a POSTed batch: fifty queries of metricql's 8 KiB, and room around
// them.
const maxBatchBodyBytes = 512 << 10

// batchRequest is a dashboard's queries over one window. The window, interval and variables
// are the batch's, since queries on different grids share no work.
type batchRequest struct {
	Queries []querySpec `json:"queries"`

	// From and To are pointers for the same reason they are on a single query:
	// an explicit 0 is the epoch, which the window rules allow, and an absent
	// field is "you choose". [queryRequest.window] resolves both, and is shared
	// so that one endpoint cannot drift from the other about what the default
	// range is.
	From     *int64              `json:"from"`
	To       *int64              `json:"to"`
	Interval int64               `json:"interval"`
	Vars     map[string][]string `json:"vars"`
}

// batchResult is one query's answer. Its code is the status that the query would have had on
// /api/v1/query.
type batchResult struct {
	// Index is the query's position in the request. Present although the array
	// is already in that order, because a result is passed around on its own
	// once a client has fanned these out to widgets, and "which query was this"
	// should survive that.
	Index int `json:"index"`
	// Status is "ok" or "error", so a client can branch without consulting the
	// code table.
	Status string `json:"status"`
	// Query is the canonical text of what was evaluated, present on a failure
	// too: for a structured entry it is the translation, and for a broken one it
	// is the only way to see which query the error belongs to when the index has
	// been lost.
	Query string `json:"query"`

	// Interval is the bucket width this query was evaluated on.
	//
	// Per result rather than per batch, which is not what this endpoint first
	// did. The batch supplies one interval and almost always every query shares
	// it — but `.rollup(method, seconds)` sets the grid of the query it is
	// written on (ADR-0016), so `sum:x{*}` and `sum:x{*}.rollup(sum, 600)` in
	// one batch are evaluated on 10s and 600s buckets. Reporting one interval
	// for the batch meant the response stated a bucket width that some of its
	// own results did not have, and there was nowhere to find the real one. A
	// query that does this shares no work with the others, which is a reason to
	// avoid writing it, not a reason for the answer to be wrong.
	//
	// Zero on a failure: there is no grid, and inventing one would be worse
	// than saying nothing.
	Interval int64 `json:"interval"`

	// Series and Warnings are always present, empty rather than absent or
	// null, on a failure as much as on a success: "this widget has nothing to
	// draw" and "this field does not exist in your version" are different
	// answers and a client should not have to guess which it got. They were
	// `omitempty` in the first draft, which quietly made every empty one of
	// them absent and contradicted the comment saying otherwise — the tests
	// below are what noticed.
	Series   []eval.Series `json:"series"`
	Warnings []string      `json:"warnings"`

	// Code and Error are the other way round: they exist only when there is a
	// failure to describe, so their absence is the signal. Status says which
	// case a client is in without it having to infer either.
	Code  int    `json:"code,omitempty"`
	Error string `json:"error,omitempty"`
}

// failed builds a result for a query that never reached the evaluator.
func failed(i int, query string, code int, err error) batchResult {
	return batchResult{
		Index: i, Status: "error", Query: query, Code: code, Error: err.Error(),
		Series: []eval.Series{}, Warnings: []string{},
	}
}

// queryBatch handles POST /api/v1/query/batch. A failed query is reported in its own entry of
// a 200, so that a typo in one widget does not blank the rest; only a bad batch is a 400.
func (m *Metrics) queryBatch(w http.ResponseWriter, r *http.Request) {
	var body batchRequest
	if err := readBodyLimit(w, r, maxBatchBodyBytes, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if len(body.Queries) == 0 {
		writeError(w, http.StatusBadRequest, errors.New("queries is required and must not be empty"))
		return
	}
	if len(body.Queries) > eval.MaxQueriesPerBatch {
		writeError(w, http.StatusBadRequest, fmt.Errorf(
			"a batch carries %d queries; the limit is %d", len(body.Queries), eval.MaxQueriesPerBatch))
		return
	}

	window := queryRequest{From: body.From, To: body.To}
	from, to := window.window(m.Clock.Now().Unix())
	// A bad window is the request's failure, not every query's.
	if err := eval.ValidateWindow(from, to, body.Interval); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	vars := foldVarNames(body.Vars)

	// A malformed query must not take a slot, or the indexes of the results shift.
	results := make([]batchResult, len(body.Queries))
	reqs := make([]eval.Request, 0, len(body.Queries))
	at := make([]int, 0, len(body.Queries))
	for i, spec := range body.Queries {
		text, warnings, err := spec.expression()
		if err != nil {
			results[i] = failed(i, spec.Q, http.StatusBadRequest, err)
			continue
		}
		expr, err := metricql.Parse(text)
		if err != nil {
			results[i] = failed(i, text, http.StatusBadRequest, err)
			continue
		}
		if warnings == nil {
			warnings = []string{}
		}
		results[i] = batchResult{
			Index: i, Query: expr.String(), Warnings: warnings, Series: []eval.Series{},
		}
		reqs = append(reqs, eval.Request{
			Expr: expr, From: from, To: to, Interval: body.Interval, Vars: vars,
		})
		at = append(at, i)
	}

	if len(reqs) > 0 {
		out, err := m.eval.Batch(r.Context(), reqs)
		if err != nil {
			writeError(w, statusFor(err), err)
			return
		}
		if abandoned(r.Context().Err(), out) {
			m.Logger.Debug("batch abandoned by the client", "queries", len(reqs))
			writeError(w, statusClientClosedRequest, errors.New("the client closed the request"))
			return
		}
		for j, o := range out {
			results[at[j]] = m.batchOutcome(results[at[j]], o)
		}
	}

	// The interval is each result's own: a .rollup() sets its grid.
	writeJSON(w, http.StatusOK, struct {
		Status  string        `json:"status"`
		From    int64         `json:"from"`
		To      int64         `json:"to"`
		Results []batchResult `json:"results"`
	}{"ok", from, to, results})
}

// abandoned reports whether the caller hung up. Both halves matter: a done context may come
// after a complete answer, and a cancelled query may be a store that gave up on a live
// request.
func abandoned(requestErr error, out []eval.Outcome) bool {
	if requestErr == nil {
		return false
	}
	return slices.ContainsFunc(out, func(o eval.Outcome) bool {
		return errors.Is(o.Err, context.Canceled)
	})
}

// batchOutcome fills in one query's answer by [statusFor]'s rules. An internal error's text
// goes to the log, since the batch answers 200.
func (m *Metrics) batchOutcome(into batchResult, o eval.Outcome) batchResult {
	if o.Err == nil {
		into.Status = "ok"
		into.Interval = o.Result.Interval
		into.Series = o.Result.Series
		if into.Series == nil {
			into.Series = []eval.Series{}
		}
		into.Warnings = append(into.Warnings, o.Result.Warnings...)
		if into.Warnings == nil {
			into.Warnings = []string{}
		}
		return into
	}
	into.Status = "error"
	into.Code = statusFor(o.Err)
	into.Series = []eval.Series{}
	switch {
	case errors.Is(o.Err, eval.ErrNoSketchStore), errors.Is(o.Err, eval.ErrSketchesDisagree):
		m.Logger.Error("query in a batch cannot be answered by this server",
			"query", into.Query, "err", o.Err)
		into.Code, into.Error = http.StatusServiceUnavailable, o.Err.Error()
	case into.Code == http.StatusInternalServerError:
		m.Logger.Error("query in a batch failed", "query", into.Query, "err", o.Err)
		into.Error = "the query could not be answered"
	case errors.Is(o.Err, context.DeadlineExceeded):
		into.Error = "the batch ran out of time before this query was evaluated"
	default:
		into.Error = o.Err.Error()
	}
	return into
}
