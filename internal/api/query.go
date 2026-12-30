package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/tuvo1106/ozymandias/internal/query/metricql"
	"github.com/tuvo1106/ozymandias/internal/query/metricql/eval"
	"github.com/tuvo1106/ozymandias/pkg/wire"
)

// maxBodyBytes bounds a POSTed query: metricql's 8 KiB, and room for the window and variables.
const maxBodyBytes = 64 << 10

// readBody decodes a JSON body strictly. MaxBytesReader and not LimitReader, which truncates
// in silence and is then reported as malformed JSON.
func readBody(w http.ResponseWriter, r *http.Request, into any) error {
	return readBodyLimit(w, r, maxBodyBytes, into)
}

// readBodyLimit is readBody with the limit named, for the batch endpoint, whose
// body is legitimately fifty times larger than one query's.
func readBodyLimit(w http.ResponseWriter, r *http.Request, limit int64, into any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return fmt.Errorf("body is larger than %d bytes", limit)
		}
		return fmt.Errorf("body: %w", err)
	}
	if dec.More() {
		return errors.New("body: trailing content after the JSON object")
	}
	return nil
}

// queryRequest is a query from either verb: `q`, or the structured parameters, never both.
type queryRequest struct {
	// querySpec is embedded rather than named so that the JSON shape is unchanged — an anonymous
	// struct's fields are flattened by encoding/json — while a batch entry, which has a query and
	// no window of its own, can be the same type and reuse the same translation instead of a second
	// copy of it that drifts.
	querySpec

	// From and To are pointers so that the JSON path can tell an explicit 0 — the epoch, which the
	// window rules allow — from a field that was not sent. The query string distinguishes them
	// already ("" versus "0"), and two spellings of one request should not disagree about what `0`
	// means. [queryRequest.window] resolves both to plain seconds.
	From *int64 `json:"from"`
	To   *int64 `json:"to"`
	// Interval needs no pointer: zero already means "you choose", both here and in eval.Request.
	Interval int64 `json:"interval"`

	// Vars binds the query's `$name` template variables, each to zero or more
	// `key:value` tags. Zero values is a dashboard's "all" selection.
	Vars map[string][]string `json:"vars"`
}

// querySpec is the two spellings of one query: the query language, or the M1 structured parameters.
// It is what a batch entry is, and what a single request carries alongside its window.
type querySpec struct {
	Q string `json:"q"`

	// The M1 structured form. [structuredExpression] turns it into `q`.
	Metric string `json:"metric"`
	Filter string `json:"filter"`
	By     string `json:"by"`
	Agg    string `json:"agg"`
}

// structured reports whether the request used the M1 parameters.
func (q *querySpec) structured() bool {
	return q.Metric != "" || q.Filter != "" || q.By != "" || q.Agg != ""
}

// readQueryRequest reads a query from either verb: GET from the query string,
// POST from a JSON body.
func (m *Metrics) readQueryRequest(w http.ResponseWriter, r *http.Request) (queryRequest, error) {
	if r.Method == http.MethodPost {
		var q queryRequest
		if err := readBody(w, r, &q); err != nil {
			return q, err
		}
		q.Vars = foldVarNames(q.Vars)
		return q, nil
	}

	v := r.URL.Query()
	var errs []error
	q := queryRequest{querySpec: querySpec{
		Q:      v.Get("q"),
		Metric: v.Get("metric"),
		Filter: v.Get("filter"),
		By:     v.Get("by"),
		Agg:    v.Get("agg"),
	}}
	if raw := v.Get("to"); raw != "" {
		q.To = ptr(intParam(raw, 0, "to (unix seconds)", &errs))
	}
	if raw := v.Get("from"); raw != "" {
		q.From = ptr(intParam(raw, 0, "from (unix seconds)", &errs))
	}
	q.Interval = intParam(v.Get("interval"), 0, "interval", &errs)
	// A cleared template variable arrives as `?var.env=`: dropped, not bound to "".
	for name, values := range v {
		after, ok := strings.CutPrefix(name, "var.")
		if !ok {
			continue
		}
		if q.Vars == nil {
			q.Vars = map[string][]string{}
		}
		// The lexer lower-cases a `$name`.
		q.Vars[strings.ToLower(after)] = slices.DeleteFunc(values, func(s string) bool {
			return strings.TrimSpace(s) == ""
		})
	}
	return q, errors.Join(errs...)
}

func ptr[T any](v T) *T { return &v }

// foldVarNames lower-cases the keys of a JSON `vars` object, so that both verbs
// agree with the lexer about which variable a name refers to.
func foldVarNames(vars map[string][]string) map[string][]string {
	if vars == nil {
		return nil
	}
	out := make(map[string][]string, len(vars))
	for name, values := range vars {
		out[strings.ToLower(name)] = values
	}
	return out
}

// window resolves From and To, defaulting to the last hour. It is the one
// place the defaults live, so both verbs get the same ones.
func (q *queryRequest) window(now int64) (from, to int64) {
	to = now
	if q.To != nil {
		to = *q.To
	}
	from = to - defaultRange
	if q.From != nil {
		from = *q.From
	}
	return from, to
}

// readQuery reads the request that both query endpoints take. If it is not usable, readQuery answers
// and returns false. text is the query as asked, for the log.
func (m *Metrics) readQuery(w http.ResponseWriter, r *http.Request) (req eval.Request, text string, warnings []string, ok bool) {
	q, err := m.readQueryRequest(w, r)
	if err == nil {
		text, warnings, err = q.expression()
	}
	if err == nil {
		req.Expr, err = metricql.Parse(text)
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return req, "", nil, false
	}
	req.From, req.To = q.window(m.Clock.Now().Unix())
	req.Interval, req.Vars = q.Interval, q.Vars
	return req, text, warnings, true
}

// failQuery answers a query that did not evaluate. what names the endpoint in the log.
func (m *Metrics) failQuery(w http.ResponseWriter, r *http.Request, what, text string, err error) {
	switch status := statusFor(err); {
	case errors.Is(err, context.Canceled) && r.Context().Err() != nil:
		m.Logger.Debug(what+" abandoned by the client", "query", text)
		writeError(w, statusClientClosedRequest, errors.New("the client closed the request"))
	case errors.Is(err, eval.ErrNoSketchStore), errors.Is(err, eval.ErrSketchesDisagree):
		m.Logger.Error(what+" cannot be answered by this server", "query", text, "err", err)
		writeError(w, http.StatusServiceUnavailable, err)
	case status == http.StatusInternalServerError:
		// A store's error can name a file or a table.
		m.Logger.Error(what+" failed", "query", text, "err", err)
		writeError(w, status, errors.New("the query could not be answered"))
	default:
		writeError(w, status, err)
	}
}

// query handles GET and POST /api/v1/query.
func (m *Metrics) query(w http.ResponseWriter, r *http.Request) {
	req, text, warnings, ok := m.readQuery(w, r)
	if !ok {
		return
	}
	res, err := m.eval.Eval(r.Context(), req)
	if err != nil {
		m.failQuery(w, r, "query", text, err)
		return
	}
	if res.Warnings = append(warnings, res.Warnings...); res.Warnings == nil {
		res.Warnings = []string{}
	}
	writeJSON(w, http.StatusOK, struct {
		Status string `json:"status"`
		Query  string `json:"query"`
		eval.Result
	}{"ok", req.Expr.String(), res})
}

// statusClientClosedRequest is nginx's 499, which log aggregators already read as "the client
// left".
const statusClientClosedRequest = 499

// statusFor decides whose fault a failed evaluation was: 400 for the query's
// (eval.ErrBadQuery), 503 for a deadline, else 500. It does not recognize context.Canceled:
// only the handler knows whether the client hung up or a store gave up.
func statusFor(err error) int {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return http.StatusServiceUnavailable
	case errors.Is(err, eval.ErrBadQuery), errors.As(err, new(*metricql.Error)):
		return http.StatusBadRequest
	default:
		return http.StatusInternalServerError
	}
}

// validate handles POST /api/v1/query/validate. It answers 200 either way, for an editor that
// asks on every keystroke.
func (m *Metrics) validate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Q string `json:"q"`
	}
	if err := readBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	type position struct {
		Msg string `json:"msg"`
		Col int    `json:"col"`
	}
	expr, err := metricql.Parse(body.Q)
	if err != nil {
		var perr *metricql.Error
		if !errors.As(err, &perr) {
			perr = &metricql.Error{Msg: err.Error(), Col: 1}
		}
		writeJSON(w, http.StatusOK, struct {
			OK    bool     `json:"ok"`
			Error position `json:"error"`
		}{false, position{perr.Msg, perr.Col}})
		return
	}
	writeJSON(w, http.StatusOK, struct {
		OK    bool   `json:"ok"`
		Query string `json:"query"`
	}{true, expr.String()})
}

// expression returns the query language text to evaluate, plus any warnings
// raised in getting there.
func (q *querySpec) expression() (string, []string, error) {
	switch {
	case q.Q != "" && q.structured():
		return "", nil, errors.New("send either q= or the metric/filter/by/agg parameters, not both")
	case q.Q != "":
		return q.Q, nil, nil
	case q.Metric == "":
		return "", nil, errors.New("q (a query) or metric (the M1 parameters) is required")
	}
	return structuredExpression(q)
}

// aggs is the allowlist for the structured `agg` parameter, which is interpolated into query
// text: `x{*}} + sum:secrets{*` must not reach it.
var aggs = []string{"avg", "sum", "min", "max", "count", "dist", "p50", "p75", "p90", "p95", "p99"}

// structuredExpression writes the structured parameters as a query. Every piece is validated
// before it is interpolated, by the parser's own rules.
func structuredExpression(q *querySpec) (string, []string, error) {
	agg := q.Agg
	if agg == "" {
		agg = "avg"
	}
	if !slices.Contains(aggs, agg) {
		return "", nil, fmt.Errorf("agg %q: want one of %s", q.Agg, strings.Join(aggs, ", "))
	}
	if !wire.ValidMetricName(q.Metric) {
		return "", nil, fmt.Errorf("metric %q is not a valid metric name", q.Metric)
	}

	var b strings.Builder
	b.WriteString(agg)
	b.WriteByte(':')
	b.WriteString(q.Metric)
	b.WriteByte('{')
	terms, warnings, err := filterTerms(q.Filter)
	if err != nil {
		return "", nil, err
	}
	if len(terms) == 0 {
		b.WriteByte('*')
	}
	b.WriteString(strings.Join(terms, ","))
	b.WriteByte('}')

	var keys []string
	for key := range strings.SplitSeq(q.By, ",") {
		key = strings.ToLower(strings.TrimSpace(key))
		if key == "" {
			continue
		}
		if !wire.ValidTag(key) {
			return "", nil, fmt.Errorf("group-by key %q is not a tag key", key)
		}
		keys = append(keys, key)
	}
	if len(keys) > 0 {
		b.WriteString(" by {")
		b.WriteString(strings.Join(keys, ","))
		b.WriteByte('}')
	}
	return b.String(), warnings, nil
}

// filterTerms translates the M1 filter syntax term by term.
func filterTerms(filter string) ([]string, []string, error) {
	var terms, warnings []string
	for term := range strings.SplitSeq(filter, ",") {
		term = strings.TrimSpace(term)
		if term == "" {
			continue
		}
		neg := strings.HasPrefix(term, "!")
		rest := strings.TrimPrefix(term, "!")
		key, value := wire.SplitTag(rest)
		// The lexer lower-cases a key.
		key = strings.ToLower(key)
		if key == "" {
			return nil, nil, fmt.Errorf("filter term %q has no tag key", term)
		}
		if !wire.ValidTag(key) {
			return nil, nil, fmt.Errorf("filter term %q: %q is not a tag key", term, key)
		}
		if strings.ContainsAny(value, "{}") {
			return nil, nil, fmt.Errorf("filter term %q: a tag value cannot contain '{' or '}'", term)
		}
		if value == "" {
			// The query language has no spelling for a bare tag. "Has the key" is wider, so say so.
			warnings = append(warnings, fmt.Sprintf(
				"the filter term %q asked for the bare tag %q, which the query language cannot express; it was widened to %s:* — use q= to be exact",
				term, key, key))
			value = "*"
		}
		if neg {
			terms = append(terms, "!"+key+":"+value)
			continue
		}
		terms = append(terms, key+":"+value)
	}
	return terms, warnings, nil
}
