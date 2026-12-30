package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/tuvo1106/ozymandias/internal/dashboard"
	"github.com/tuvo1106/ozymandias/internal/meta"
	"github.com/tuvo1106/ozymandias/pkg/wire"
)

// maxServices bounds a services listing. Past eval.MaxSeriesPerNode, which it equals, a
// template's own queries would be refused.
const maxServices = 1000

// maxLookups bounds the tag-index lookups of one request. Without it one GET could ask the
// store about every metric of any number of templates. A count, not a deadline, so that the
// answer does not depend on load.
const maxLookups = 500

// TagValueReader is what template instantiation needs from the metric store:
// the values a tag key takes on a metric.
//
// An interface, and this narrow, for the usual two reasons — a handler test
// should not need a TSDB to prove that an unknown service is a 404, and the
// dashboard endpoints have no business with the other six methods of
// [tsdb.MetricStore] — Append least of all.
type TagValueReader interface {
	TagValues(ctx context.Context, metric, key string, limit int) ([]string, error)
}

// templateRow is a stored template and its parsed definition.
type templateRow struct {
	row meta.DashboardRow
	def dashboard.Dashboard
}

// discovery is what both template endpoints learn from the store: the templates, and the
// services they cover.
type discovery struct {
	// templates are the ones that can be instantiated: a row that says it is a
	// template and does not validate is not here, it is in unreadable.
	templates []templateRow
	// services is the complete set only when [Dashboards.discover] was asked
	// for no particular name. Given one, it stops as soon as that name turns
	// up, so this holds however much of the set it took to find it — enough to
	// answer "is this a service?" and not something to serve as a list.
	services  []string
	truncated bool
	// stopped names the budget that ran out, because the two mean different
	// things to whoever reads the 404 that follows: "" for neither,
	// stoppedServices for more services than the cap, stoppedLookups for more
	// distinct metrics to ask about than the cap. Saying the wrong one sends an
	// operator after a problem they do not have.
	stopped string
	// unreadable names the rows that were dropped, so the response can say a
	// template exists and could not be used — the same bargain
	// [Dashboards.list] strikes, for the same reason: a hand-edited row should
	// cost its own entry, not everybody's dashboards.
	unreadable []int64
}

// The budgets [Dashboards.discover] can run out of.
const (
	stoppedServices = "services"
	stoppedLookups  = "lookups"
)

// discover reads the templates and the services they cover, which are the tag values of the
// metrics that the templates query (ADR-0020).
//
// A template that does not validate is named in unreadable. Any later error is this build's
// fault: Parse has refused everything else.
//
// A non-empty want stops the search once that service turns up, before the lookup budget runs
// out on other templates. services is then partial.
func (d *Dashboards) discover(ctx context.Context, want string) (discovery, error) {
	rows, err := d.Store.Dashboards(ctx)
	if err != nil {
		return discovery{}, err
	}
	out := discovery{unreadable: []int64{}}
	seen := map[string]bool{}
	// Templates overlap: without this each spends the lookup budget on the same pairs.
	asked := map[string][]string{}
	lookups := 0
	found := func() bool { return want != "" && seen[want] }
	for _, row := range rows {
		// Cheaper than Parse, which runs the query parser over the whole definition.
		if !claimsTemplate(row.Definition) {
			continue
		}
		def, err := dashboard.Parse(row.Definition)
		if err != nil {
			d.logDropped(row, err, "a template dashboard does not validate, so it is instantiated for nobody")
			out.unreadable = append(out.unreadable, row.ID)
			continue
		}
		d.forget(report{row.ID, reportTemplate})
		metrics, err := def.Metrics()
		if err != nil {
			return discovery{}, fmt.Errorf("dashboard %d validated and then would not read: %w", row.ID, err)
		}
		key := def.ServiceTag()
		for _, m := range metrics {
			if found() {
				break
			}
			series := m
			if d.isDistribution(m) {
				series += wire.SuffixCount
			}
			cached, ok := asked[series+"\x00"+key]
			if !ok {
				if lookups >= maxLookups {
					out.stopped, out.truncated = stoppedLookups, true
					break
				}
				if len(seen) > maxServices {
					break
				}
				lookups++
				// One past the cap, so that a full list and a truncated one differ.
				cached, err = d.Values.TagValues(ctx, series, key, maxServices+1)
				if err != nil {
					return discovery{}, fmt.Errorf("the values of %s on %s: %w", key, series, err)
				}
				asked[series+"\x00"+key] = cached
			}
			for _, v := range cached {
				// A tag value is free text: `service: ` is accepted.
				if strings.TrimSpace(v) != "" {
					seen[v] = true
				}
			}
		}
		out.templates = append(out.templates, templateRow{row: row, def: def})
	}
	// null and [] differ to a JavaScript client.
	out.services = slices.AppendSeq([]string{}, maps.Keys(seen))
	slices.Sort(out.services)
	if len(out.services) > maxServices {
		out.services = out.services[:maxServices]
		out.stopped, out.truncated = stoppedServices, true
	}
	return out, nil
}

// claimsTemplate reports whether these bytes mean to be a template, without validating them:
// so that a broken one can be named, and an ordinary dashboard costs no parse.
func claimsTemplate(def []byte) bool {
	var head struct {
		Template bool `json:"template"`
	}
	return json.Unmarshal(def, &head) == nil && head.Template
}

// isDistribution reports whether a metric's tags live on its `.count` (wire protocol §D). An
// unknown metric is not one.
func (d *Dashboards) isDistribution(metric string) bool {
	m, ok := d.Types.Metric(metric)
	return ok && m.Type == wire.KindDistribution
}

// ready answers 503 if this build has no metric store or registry: "no services" would be a
// lie.
func (d *Dashboards) ready(w http.ResponseWriter) bool {
	if d.Values == nil || d.Types == nil {
		writeError(w, http.StatusServiceUnavailable,
			errors.New("this server cannot instantiate dashboard templates: it has no metric store to discover services from"))
		return false
	}
	return true
}

// services handles GET /api/v1/dashboards/services.
func (d *Dashboards) services(w http.ResponseWriter, r *http.Request) {
	if !d.ready(w) {
		return
	}
	disc, err := d.discover(r.Context(), "")
	if err != nil {
		d.fail(w, r, "discovering the services templates cover", err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Status     string   `json:"status"`
		Count      int      `json:"count"`
		Services   []string `json:"services"`
		Truncated  bool     `json:"truncated"`
		Unreadable []int64  `json:"unreadable"`
	}{"ok", len(disc.services), disc.services, disc.truncated, disc.unreadable})
}

// serviceDashboard is one instantiated template on the wire. The definition is nested, not
// spliced as in storedDashboard, because it is not the author's bytes.
type serviceDashboard struct {
	// TemplateID and TemplateUID say which stored template this came from, so
	// that "this chart is wrong" leads to the file to edit.
	TemplateID  int64               `json:"template_id"`
	TemplateUID string              `json:"template_uid,omitempty"`
	Service     string              `json:"service"`
	Dashboard   dashboard.Dashboard `json:"dashboard"`
}

// serviceDashboards handles GET /api/v1/dashboards/service/{name}. It answers a list: a
// deployment can have several templates.
func (d *Dashboards) serviceDashboards(w http.ResponseWriter, r *http.Request) {
	if !d.ready(w) {
		return
	}
	name := r.PathValue("name")
	// Bounds what the 404 quotes.
	if len(name) > wire.MaxTagLen {
		writeError(w, http.StatusBadRequest, fmt.Errorf(
			"a service name is at most %d bytes, the limit on a whole tag; this one is %d", wire.MaxTagLen, len(name)))
		return
	}
	disc, err := d.discover(r.Context(), name)
	if err != nil {
		d.fail(w, r, "discovering the services templates cover", err)
		return
	}
	// A grid of empty charts would read as "the service is down", not "misspelt".
	if !slices.Contains(disc.services, name) {
		msg := fmt.Errorf(
			"no service named %q reports a metric any template dashboard queries", name)
		switch disc.stopped {
		case stoppedServices:
			msg = fmt.Errorf("%w — and this server has more than %d services, so the search stopped before covering them all",
				msg, maxServices)
		case stoppedLookups:
			msg = fmt.Errorf("%w — and the templates here name more than %d distinct metrics between them, so the search stopped before asking about them all",
				msg, maxLookups)
		}
		writeError(w, http.StatusNotFound, msg)
		return
	}
	out := make([]serviceDashboard, 0, len(disc.templates))
	for _, t := range disc.templates {
		inst, err := t.def.Instantiate(name)
		if err != nil {
			// Ours, not the caller's, so not d.fail, which would answer 400.
			d.Logger.Error("a template validated and then would not instantiate",
				"id", t.row.ID, "uid", t.row.UID, "service", name, "err", err)
			writeError(w, http.StatusInternalServerError,
				errors.New("the request could not be completed"))
			return
		}
		out = append(out, serviceDashboard{
			TemplateID:  t.row.ID,
			TemplateUID: t.row.UID,
			Service:     name,
			Dashboard:   inst,
		})
	}
	writeJSON(w, http.StatusOK, struct {
		Status     string             `json:"status"`
		Service    string             `json:"service"`
		Count      int                `json:"count"`
		Dashboards []serviceDashboard `json:"dashboards"`
		Unreadable []int64            `json:"unreadable"`
	}{"ok", name, len(out), out, disc.unreadable})
}
