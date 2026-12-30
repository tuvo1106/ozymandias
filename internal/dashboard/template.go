package dashboard

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/tuvo1106/ozymandias/internal/query/metricql"
)

// Metrics returns the metric names this definition's queries read, as written, sorted and unique. A
// query that does not parse is an error: skipping it would silently shorten the list of services a
// template covers.
func (d *Dashboard) Metrics() ([]string, error) {
	var out []string
	for i := range d.Widgets {
		for j := range d.Widgets[i].Queries {
			q := d.Widgets[i].Queries[j].Q
			if strings.TrimSpace(q) == "" {
				continue
			}
			expr, err := metricql.Parse(q)
			if err != nil {
				return nil, fmt.Errorf("widgets[%d] query[%d]: %w", i, j, err)
			}
			metricql.Walk(expr, func(n metricql.Node) {
				if leaf, ok := n.(*metricql.Query); ok {
					out = append(out, leaf.Metric)
				}
			})
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// ServiceTag is the tag key this template is instantiated over: the `tag` of
// its `service` variable, which is not always "service" — a dashboard may call
// a variable `service` while the store spells the label `service.name`.
//
// Empty if there is no such variable, which [Dashboard.Validate] refuses for a template.
func (d *Dashboard) ServiceTag() string {
	for _, v := range d.TemplateVars {
		if strings.EqualFold(strings.TrimSpace(v.Name), TemplateVarService) {
			return strings.ToLower(strings.TrimSpace(v.Tag))
		}
	}
	return ""
}

// Instantiate returns this template bound to one service: the `service` variable's default is set,
// and the queries keep their `$service`. `template` and `uid` are cleared, since an instance is
// neither a template nor stored, and the title gains the service name.
//
// The result passes [Dashboard.Validate], so a copy of it can be saved. The description is kept, so
// a template's should describe the content.
func (d *Dashboard) Instantiate(service string) (Dashboard, error) {
	if !d.Template {
		return Dashboard{}, invalidf("%q is not a template, so there is nothing to instantiate", d.Title)
	}
	if strings.TrimSpace(service) == "" {
		return Dashboard{}, invalidf("a template is instantiated for a named service, and this name is empty")
	}
	out := *d
	out.Template = false
	out.UID = ""
	out.Title = instanceTitle(d.Title, service)
	// Cloned because the loop writes to its elements. Widgets are shared, since nothing writes to
	// them.
	out.TemplateVars = slices.Clone(d.TemplateVars)
	bound := false
	for i := range out.TemplateVars {
		if strings.EqualFold(strings.TrimSpace(out.TemplateVars[i].Name), TemplateVarService) {
			out.TemplateVars[i].Default = service
			bound = true
		}
	}
	if !bound {
		return Dashboard{}, invalidf(
			"%q is marked as a template but declares no %q variable, so there is nothing to bind",
			d.Title, TemplateVarService)
	}
	return out, nil
}

// instanceTitle appends the service to a template's title, within [MaxTitle]. The service
// survives and the title is cut, because the service tells instances apart.
func instanceTitle(title, service string) string {
	suffix := ": " + service
	// A suffix that exactly fills the limit is still a title.
	if room := MaxTitle - len(suffix); room >= 0 {
		return truncate(title, room) + suffix
	}
	return truncate(service, MaxTitle)
}

// truncate cuts s to at most n bytes without splitting a rune. A negative n fits nothing.
func truncate(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
