package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/tuvo1106/ozymandias/internal/clock"
	"github.com/tuvo1106/ozymandias/internal/dashboard"
	"github.com/tuvo1106/ozymandias/internal/meta"
)

// maxDefinitionBytes bounds a stored definition. A dashboard is a document
// somebody wrote, not an upload: 100 widgets of queries and markdown fits in a
// few tens of kilobytes, and the limit exists so that one POST cannot turn the
// metadata database into a blob store.
const maxDefinitionBytes = 1 << 20

// DashboardStore is what the dashboard endpoints need from the metadata
// database. An interface rather than *meta.DB so that a handler test does not
// need a SQLite file to prove that a 404 is a 404.
type DashboardStore interface {
	Dashboards(ctx context.Context) ([]meta.DashboardRow, error)
	Dashboard(ctx context.Context, id int64) (meta.DashboardRow, error)
	CreateDashboard(ctx context.Context, row meta.DashboardRow, now time.Time) (meta.DashboardRow, error)
	UpdateDashboard(ctx context.Context, id int64, row meta.DashboardRow, now time.Time) (meta.DashboardRow, error)
	DeleteDashboard(ctx context.Context, id int64) error
}

// Dashboards serves dashboard CRUD.
//
// Definitions are validated on the way in and returned verbatim on the way
// out. "Verbatim" is deliberate: the stored bytes are what the author wrote, so
// a GET after a PUT gives back the same JSON rather than this build's
// re-encoding of it — which keeps a dashboard exported from one ozyd and
// imported into another from acquiring spurious diffs.
type Dashboards struct {
	Store  DashboardStore
	Clock  clock.Clock  // default clock.Real()
	Logger *slog.Logger // nil discards

	// Values discovers the services a template dashboard is instantiated for.
	// Nil, like Types, means the two template endpoints answer 503 rather than
	// answering "no services" — see [Dashboards.ready].
	Values TagValueReader
	// Types tells a distribution from a gauge, because a distribution's tags
	// live on its `.count` series and that is where service discovery has to
	// look for them.
	Types MetricTypes

	// mu guards reported, which remembers why each unusable row was unusable so
	// that a broken one is logged once rather than once per request — see
	// [Dashboards.logOnce].
	mu       sync.Mutex
	reported map[report]string
}

// report identifies one complaint about one row: which row, and which condition
// was found wrong with it.
//
// The condition is part of the key because the conditions are independent. A
// definition that does not parse is still spliceable — the CRUD endpoints serve
// the stored bytes back without interpreting them — so one row can be perfectly
// serveable by `GET /api/v1/dashboards` and unusable as a template. Keyed on the
// id alone, a client polling both would clear one condition's record by
// succeeding at the other, and the "say it once" this exists for would become
// "say it every other request".
type report struct {
	id   int64
	what string
}

// The conditions a [report] can be about.
const (
	reportEncode   = "encode"
	reportTemplate = "template"
)

// Register mounts the endpoints on mux.
func (d *Dashboards) Register(mux *http.ServeMux) {
	if d.Clock == nil {
		d.Clock = clock.Real()
	}
	if d.Logger == nil {
		d.Logger = slog.New(slog.DiscardHandler)
	}
	mux.HandleFunc("GET /api/v1/dashboards", d.list)
	mux.HandleFunc("POST /api/v1/dashboards", d.create)
	mux.HandleFunc("GET /api/v1/dashboards/{id}", d.get)
	mux.HandleFunc("PUT /api/v1/dashboards/{id}", d.update)
	mux.HandleFunc("DELETE /api/v1/dashboards/{id}", d.delete)
	mux.HandleFunc("GET /api/v1/dashboards/services", d.services)
	mux.HandleFunc("GET /api/v1/dashboards/service/{name}", d.serviceDashboards)
}

// storedDashboard is one dashboard on the wire: the database's columns, then
// the author's definition inlined rather than nested.
//
// Inlined because a client that has just fetched a dashboard wants to render
// it, and `{"id":1,"definition":{…}}` makes every widget access go through a
// wrapper for no gain. json.RawMessage keeps the author's bytes intact through
// the round trip.
type storedDashboard struct {
	ID          int64     `json:"id"`
	Provisioned bool      `json:"provisioned"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	// Definition is the stored JSON, spliced in by MarshalJSON below.
	Definition json.RawMessage `json:"-"`
}

// dashboardMetadata is the database's half of a stored dashboard: the columns the
// response adds to the author's definition.
//
// A named type at package scope rather than one declared inside MarshalJSON, so
// that a test can compare its field names against [reservedFields] — the list a
// definition is refused for claiming. Two copies of "which keys belong to the
// database" that can drift apart is how that defence becomes imaginary again.
type dashboardMetadata struct {
	ID          int64     `json:"id"`
	Provisioned bool      `json:"provisioned"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// reservedFields are the keys [dashboardMetadata] contributes to a response. A
// stored definition containing any of them is refused rather than served — see
// [storedDashboard.MarshalJSON].
var reservedFields = []string{"id", "provisioned", "created_at", "updated_at"}

// MarshalJSON splices the definition's fields alongside the metadata, so the
// response is one flat object.
//
// Hand-written rather than an embedded struct, because the definition is spliced
// as bytes rather than decoded and re-encoded. What that buys is narrow: the
// author's key *order* survives, which a map would sort, and so does every number
// exactly as written, which a map would turn into a float64 — 12345678901234567890
// comes back itself rather than as 1.2345678901234567e+19. What does *not* survive
// is whitespace and HTML escaping: encoding/json runs a custom MarshalJSON's bytes
// through compact and escapes <, > and & inside strings. The *stored* bytes are
// untouched either way.
//
// # The metadata cannot be overridden
//
// Splicing means reasoning about bytes, and three things about them are easy to
// get wrong:
//
//   - The definition's last byte need not be '}'. One read from a file ends with
//     a newline.
//   - len(def) > 2 does not mean "has fields". `{ }` and `{\n}` have none, and
//     merging them as if they did leaves a trailing comma.
//   - The order of the two halves does not protect the metadata. Parsers happen
//     to keep the last of two duplicate keys, but JSON does not promise it, and
//     encoding/json/v2 rejects duplicates outright.
//
// So the body is trimmed before it is tested, and a definition carrying one of the
// four [reservedFields] is *refused*. The metadata still goes last, as a second
// line of defence.
//
// Refused rather than served with those keys stripped, which would keep the
// dashboard renderable: stripping means cutting a member out of raw bytes. Such a
// row cannot be created through the API or by provisioning — dashboard.Parse
// refuses unknown fields on both paths — so it is a hand-edited database, and the
// useful answer to one is which row and why. It costs a decode of the definition
// on the way out, into map[string]json.RawMessage so that only the top level is
// interpreted and nothing is re-encoded.
//
// # What catches a malformed definition
//
// The decode above, and the encoder afterwards, which validates what a custom
// MarshalJSON returns. The caller then answers a 500 rather than an empty 200, and
// the error names the dashboard; it reaches the log only because the handlers
// marshal through writeJSONErr.
func (s storedDashboard) MarshalJSON() ([]byte, error) {
	head, err := json.Marshal(dashboardMetadata{s.ID, s.Provisioned, s.CreatedAt.UTC(), s.UpdatedAt.UTC()})
	if err != nil {
		return nil, err
	}
	def := bytes.TrimSpace(s.Definition)
	if len(def) == 0 {
		def = []byte("{}")
	}
	if def[0] != '{' || def[len(def)-1] != '}' {
		return nil, fmt.Errorf("dashboard %d: the stored definition is not a JSON object", s.ID)
	}
	name, err := s.reservedField(def)
	if err != nil {
		return nil, err
	}
	if name != "" {
		return nil, fmt.Errorf(
			"dashboard %d: the stored definition contains %q, which the database owns — fix the row",
			s.ID, name)
	}
	body := bytes.TrimSpace(def[1 : len(def)-1])
	merged := make([]byte, 0, len(head)+len(body)+1)
	merged = append(merged, '{')
	if len(body) > 0 {
		merged = append(merged, body...)
		merged = append(merged, ',')
	}
	merged = append(merged, head[1:]...)
	return merged, nil
}

// reservedField reports the first of [reservedFields] the definition claims, or
// "" if it claims none.
//
// The values are decoded as json.RawMessage so that only the top level is
// interpreted: what gets spliced is still the definition's own bytes, and a
// number buried in a widget is never turned into a float64 and back.
func (s storedDashboard) reservedField(def []byte) (string, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(def, &top); err != nil {
		return "", fmt.Errorf("dashboard %d: the stored definition is not valid JSON: %w", s.ID, err)
	}
	for _, name := range reservedFields {
		if _, ok := top[name]; ok {
			return name, nil
		}
	}
	return "", nil
}

func rowToWire(r meta.DashboardRow) storedDashboard {
	return storedDashboard{
		ID:          r.ID,
		Provisioned: r.Provisioned,
		CreatedAt:   r.CreatedAt,
		UpdatedAt:   r.UpdatedAt,
		Definition:  json.RawMessage(r.Definition),
	}
}

func (d *Dashboards) list(w http.ResponseWriter, r *http.Request) {
	rows, err := d.Store.Dashboards(r.Context())
	if err != nil {
		d.fail(w, r, "listing dashboards", err)
		return
	}
	// A row at a time, so that a bad definition costs only its own entry.
	out := make([]json.RawMessage, 0, len(rows))
	unreadable := []int64{}
	for _, row := range rows {
		body, err := json.Marshal(rowToWire(row))
		if err != nil {
			d.logUnreadable(row, err, "a stored dashboard could not be encoded; it is omitted from the list")
			unreadable = append(unreadable, row.ID)
			continue
		}
		d.encoded(row.ID)
		out = append(out, body)
	}
	writeJSON(w, http.StatusOK, struct {
		Status     string            `json:"status"`
		Count      int               `json:"count"`
		Dashboards []json.RawMessage `json:"dashboards"`
		Unreadable []int64           `json:"unreadable"`
	}{"ok", len(out), out, unreadable})
}

func (d *Dashboards) get(w http.ResponseWriter, r *http.Request) {
	id, ok := d.pathID(w, r)
	if !ok {
		return
	}
	row, err := d.Store.Dashboard(r.Context(), id)
	if err != nil {
		d.fail(w, r, "reading a dashboard", err)
		return
	}
	d.writeDashboard(w, http.StatusOK, row)
}

// writeDashboard answers with one stored dashboard, logging the id if its
// definition cannot be spliced.
//
// The logging is the point. A row that will not marshal is a row somebody has to
// go and fix, and the response deliberately says nothing about it, so the log is
// the only place the id can appear.
func (d *Dashboards) writeDashboard(w http.ResponseWriter, code int, row meta.DashboardRow) {
	if err := writeJSONErr(w, code, rowToWire(row)); err != nil {
		d.logUnreadable(row, err, "a stored dashboard could not be encoded")
		return
	}
	d.encoded(row.ID)
}

// logUnreadable reports a row whose definition could not be encoded: once per
// row, and again only if the reason changes.
//
// Not on every request: the list endpoint is what a
// dashboard picker polls, and a hand-edited row stays broken until somebody fixes
// the database — so an Error record per poll is an unbounded stream of identical
// lines, burying everything else in the log for a condition that is not going to
// change. The durable signal is `unreadable` in the response; the log's job is to
// say *why*, and it only has to say it once.
//
// Keyed on the reason as well as the id, so that a row edited into a different
// kind of broken is still heard, and cleared by [Dashboards.encoded] when a row
// comes back, so that a row which breaks twice is reported twice.
func (d *Dashboards) logUnreadable(row meta.DashboardRow, err error, msg string) {
	d.logOnce(report{row.ID, reportEncode}, row, err, msg)
}

// logDropped reports a row that could not be used as a template, under the same
// rule and for the same reasons as [Dashboards.logUnreadable]: the durable
// signal is `unreadable` in the response, and the log's job is to say why once.
func (d *Dashboards) logDropped(row meta.DashboardRow, err error, msg string) {
	d.logOnce(report{row.ID, reportTemplate}, row, err, msg)
}

func (d *Dashboards) logOnce(key report, row meta.DashboardRow, err error, msg string) {
	reason := err.Error()
	d.mu.Lock()
	last, seen := d.reported[key]
	if d.reported == nil {
		d.reported = make(map[report]string)
	}
	d.reported[key] = reason
	d.mu.Unlock()
	if seen && last == reason {
		return
	}
	d.Logger.Error(msg, "id", row.ID, "uid", row.UID, "err", err)
}

// forget drops a row's record of one condition, so that a row which breaks,
// gets fixed and breaks again the same way is reported both times.
func (d *Dashboards) forget(key report) {
	d.mu.Lock()
	delete(d.reported, key)
	d.mu.Unlock()
}

// encoded forgets a row that marshalled cleanly.
func (d *Dashboards) encoded(id int64) { d.forget(report{id, reportEncode}) }

func (d *Dashboards) create(w http.ResponseWriter, r *http.Request) {
	data, def, ok := d.readDefinition(w, r)
	if !ok {
		return
	}
	row, err := d.Store.CreateDashboard(r.Context(), meta.DashboardRow{
		UID:         def.UID,
		Title:       def.Title,
		Description: def.Description,
		Definition:  data,
	}, d.Clock.Now())
	if err != nil {
		d.fail(w, r, "creating a dashboard", err)
		return
	}
	w.Header().Set("Location", "/api/v1/dashboards/"+strconv.FormatInt(row.ID, 10))
	d.writeDashboard(w, http.StatusCreated, row)
}

func (d *Dashboards) update(w http.ResponseWriter, r *http.Request) {
	id, ok := d.pathID(w, r)
	if !ok {
		return
	}
	data, def, ok := d.readDefinition(w, r)
	if !ok {
		return
	}
	row, err := d.Store.UpdateDashboard(r.Context(), id, meta.DashboardRow{
		UID:         def.UID,
		Title:       def.Title,
		Description: def.Description,
		Definition:  data,
	}, d.Clock.Now())
	if err != nil {
		d.fail(w, r, "updating a dashboard", err)
		return
	}
	d.writeDashboard(w, http.StatusOK, row)
}

func (d *Dashboards) delete(w http.ResponseWriter, r *http.Request) {
	id, ok := d.pathID(w, r)
	if !ok {
		return
	}
	if err := d.Store.DeleteDashboard(r.Context(), id); err != nil {
		d.fail(w, r, "deleting a dashboard", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// readDefinition reads, parses and validates a definition from the body,
// returning the original bytes as well as the parsed form.
//
// Both, because the two have different jobs: the parsed definition supplies the
// columns and proves the thing is usable, and the original bytes are what gets
// stored so that a round trip does not rewrite the author's JSON.
func (d *Dashboards) readDefinition(w http.ResponseWriter, r *http.Request) ([]byte, dashboard.Dashboard, bool) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxDefinitionBytes))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeError(w, http.StatusBadRequest,
				fmt.Errorf("a dashboard definition is larger than %d bytes", maxDefinitionBytes))
			return nil, dashboard.Dashboard{}, false
		}
		writeError(w, http.StatusBadRequest, fmt.Errorf("reading the body: %w", err))
		return nil, dashboard.Dashboard{}, false
	}
	def, err := dashboard.Parse(data)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return nil, dashboard.Dashboard{}, false
	}
	return data, def, true
}

// pathID reads the {id} wildcard.
func (d *Dashboards) pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	raw := r.PathValue("id")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, fmt.Errorf("%q is not a dashboard id", raw))
		return 0, false
	}
	return id, true
}

// fail turns a store error into a status.
//
// The three that are the caller's get their own code and keep their message:
// nothing there (404), a definition the caller may not write (409), and a
// definition that does not validate (400, raised before we get here). Anything
// else is ours, so it is logged and answered with nothing useful — the same
// rule the query endpoint follows, for the same reason.
func (d *Dashboards) fail(w http.ResponseWriter, r *http.Request, what string, err error) {
	switch {
	case errors.Is(err, context.Canceled) && r.Context().Err() != nil:
		d.Logger.Debug("dashboard request abandoned by the client", "what", what)
		writeError(w, statusClientClosedRequest, errors.New("the client closed the request"))
	case errors.Is(err, meta.ErrNoDashboard):
		writeError(w, http.StatusNotFound, err)
	case errors.Is(err, meta.ErrDuplicateUID):
		writeError(w, http.StatusConflict, err)
	case errors.Is(err, meta.ErrProvisioned):
		writeError(w, http.StatusConflict, fmt.Errorf(
			"%w — edit the file it is provisioned from, or the next restart will undo this", err))
	case errors.Is(err, dashboard.ErrInvalid):
		writeError(w, http.StatusBadRequest, err)
	default:
		d.Logger.Error("dashboard request failed", "what", what, "err", err)
		writeError(w, http.StatusInternalServerError, errors.New("the request could not be completed"))
	}
}

// ProvisionStore adapts *meta.DB to the narrow interface
// [dashboard.Provision] asks for.
//
// The adapter exists so that internal/dashboard does not import internal/meta:
// a definition is a domain concept and should not know what database is under
// it. Six lines here is the whole price of that.
type ProvisionStore struct{ DB *meta.DB }

// UpsertProvisionedDashboard implements dashboard.Store.
func (p ProvisionStore) UpsertProvisionedDashboard(ctx context.Context, row dashboard.Row, now time.Time) (bool, error) {
	_, changed, err := p.DB.UpsertProvisionedDashboard(ctx, meta.DashboardRow{
		UID:         row.UID,
		Title:       row.Title,
		Description: row.Description,
		Definition:  row.Definition,
	}, now)
	return changed, err
}
