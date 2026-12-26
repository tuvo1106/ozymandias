package otlp

import (
	"slices"
	"strings"
	"time"

	"github.com/tuvo1106/ozymandias/pkg/wire"
)

// source is the source label of every log this receiver takes.
const source = "otlp"

// logs maps one resource's log records. host and tags are the agent's own. A
// record that fails validation is left out and described in the second result.
func (m *mapper) logs(b batch[logRecord], host string, tags []string, now time.Time) ([]wire.Log, []string) {
	p := readResource(b.resource)
	tags = slices.Clone(tags)
	for _, t := range [][2]string{{"env", p.env}, {"version", p.version}} {
		if t[1] == "" {
			continue
		}
		// The sender is believed over the agent's default.
		tags = slices.DeleteFunc(tags, func(have string) bool { return strings.HasPrefix(have, t[0]+":") })
		if tag, ok := wire.NormalizeTag(wire.JoinTag(t[0], t[1])); ok {
			tags = append(tags, tag)
		}
	}
	tags = wire.CanonicalTags(tags)
	var out []wire.Log
	var refused []string
	for i := range b.records {
		l := m.log(&b.records[i], now)
		l.Service, l.Source, l.Host, l.Tags = p.service, source, host, tags
		if err := wire.ValidateLog(&l, wire.DecodeOptions{Now: now}); err != nil {
			refused = append(refused, err.Error())
			continue
		}
		wire.TruncateMessage(&l)
		out = append(out, l)
	}
	return out, refused
}

func (m *mapper) log(r *logRecord, now time.Time) wire.Log {
	l := wire.Log{Ts: int64(r.time / 1e6), Status: logStatus(r.severity, r.severityText), Message: asText(m.clean(r.body))}
	if r.time == 0 {
		l.Ts = int64(r.observed / 1e6)
	}
	if l.Ts == 0 {
		l.Ts = now.UnixMilli()
	}
	if l.Message == "" {
		l.Message = r.event
	}
	if strings.Trim(r.traceID, "0") != "" {
		l.TraceID = r.traceID
	}
	if strings.Trim(r.spanID, "0") != "" {
		l.SpanID = r.spanID
	}
	a := newAttributes(r.attrs)
	m.cleanAll(a)
	for from, to := range map[string]string{
		"exception.type": "error.type", "exception.message": "error.message", "exception.stacktrace": "error.stack",
	} {
		if v := a.take(from); v != "" {
			a[to] = v
		}
	}
	if _, ok := a["logger"]; !ok && r.logger != "" {
		a["logger"] = shared(r.logger)
	}
	l.Message, _ = m.redact.String(l.Message)
	if len(a) > 0 {
		l.Attrs = a
	}
	return l
}

// logStatus maps OTLP's 24 severities, four to a level with trace below debug. A
// record without one is read by its text, and one without either is info.
func logStatus(severity int, text string) string {
	switch {
	case severity >= 21:
		return wire.StatusCritical
	case severity >= 17:
		return wire.StatusError
	case severity >= 13:
		return wire.StatusWarn
	case severity >= 9:
		return wire.StatusInfo
	case severity >= 1:
		return wire.StatusDebug
	}
	switch strings.ToLower(text) {
	case "trace", "debug":
		return wire.StatusDebug
	case "warn", "warning":
		return wire.StatusWarn
	case "error":
		return wire.StatusError
	case "fatal", "critical", "panic":
		return wire.StatusCritical
	}
	return wire.StatusInfo
}
