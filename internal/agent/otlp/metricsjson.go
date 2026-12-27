package otlp

import (
	"encoding/json"
	"fmt"
)

type jsonMetric struct {
	Name  string `json:"name"`
	Gauge *struct {
		Points []json.RawMessage `json:"dataPoints"`
	} `json:"gauge"`
	Sum *struct {
		Points      []json.RawMessage `json:"dataPoints"`
		Temporality int               `json:"aggregationTemporality"`
		Monotonic   bool              `json:"isMonotonic"`
	} `json:"sum"`
	Histogram *struct {
		Points      []json.RawMessage `json:"dataPoints"`
		Temporality int               `json:"aggregationTemporality"`
	} `json:"histogram"`
	Exponential *struct {
		Points []json.RawMessage `json:"dataPoints"`
	} `json:"exponentialHistogram"`
	Summary *struct {
		Points []json.RawMessage `json:"dataPoints"`
	} `json:"summary"`
}

type jsonPoint struct {
	Attributes []jsonAttr  `json:"attributes"`
	Start      jsonNanos   `json:"startTimeUnixNano"`
	Time       jsonNanos   `json:"timeUnixNano"`
	Double     *jsonFloat  `json:"asDouble"`
	Int        *jsonInt    `json:"asInt"`
	Flags      uint32      `json:"flags"`
	Sum        *jsonFloat  `json:"sum"`
	Counts     []jsonNanos `json:"bucketCounts"` // also a fixed64
	Bounds     []jsonFloat `json:"explicitBounds"`
}

// flagNoValue is DataPointFlags' "no recorded value".
const flagNoValue = 1

func jsonMetrics(body []byte) ([]batch[point], int, error) {
	var req struct {
		ResourceMetrics []struct {
			Resource     jsonResource `json:"resource"`
			ScopeMetrics []struct {
				Scope struct {
					Name       string     `json:"name"`
					Version    string     `json:"version"`
					Attributes []jsonAttr `json:"attributes"`
				} `json:"scope"`
				Metrics []json.RawMessage `json:"metrics"`
			} `json:"scopeMetrics"`
		} `json:"resourceMetrics"`
	}
	if err := unmarshal(body, &req); err != nil {
		return nil, 0, err
	}
	var out []batch[point]
	n, bad := &budget{}, 0
	for _, rm := range req.ResourceMetrics {
		b := batch[point]{resource: jsonAttrs(rm.Resource.Attributes, 0)}
		for _, sm := range rm.ScopeMetrics {
			scope := fmt.Sprintf("%q %q %s", sm.Scope.Name, sm.Scope.Version, streamKey(jsonAttrs(sm.Scope.Attributes, 0)))
			for _, raw := range sm.Metrics {
				var j jsonMetric
				if json.Unmarshal(raw, &j) != nil {
					bad++
					continue
				}
				points, like := j.points()
				like.scope = scope
				for _, raw := range points {
					if err := n.record(); err != nil {
						return nil, 0, err
					}
					p, ok := like.with(raw)
					if !ok {
						bad++
						continue
					}
					b.records = append(b.records, p)
				}
			}
		}
		if len(b.records) > 0 {
			out = append(out, b)
		}
	}
	return out, bad, nil
}

// points returns the metric's data points and what they have in common.
func (j *jsonMetric) points() ([]json.RawMessage, point) {
	like := point{metric: j.Name}
	switch {
	case j.Gauge != nil:
		like.kind = gaugePoint
		return j.Gauge.Points, like
	case j.Sum != nil:
		like.kind, like.temporality = upDownPoint, j.Sum.Temporality
		if j.Sum.Monotonic {
			like.kind = counterPoint
		}
		return j.Sum.Points, like
	case j.Histogram != nil:
		like.kind, like.temporality = histogramPoint, j.Histogram.Temporality
		return j.Histogram.Points, like
	}
	like.kind = unsupportedPoint
	switch {
	case j.Exponential != nil:
		return j.Exponential.Points, like
	case j.Summary != nil:
		return j.Summary.Points, like
	}
	return nil, like
}

func (p point) with(raw json.RawMessage) (point, bool) {
	if p.kind == unsupportedPoint {
		return p, true
	}
	var j jsonPoint
	if json.Unmarshal(raw, &j) != nil {
		return p, false
	}
	p.attrs, p.start, p.time = jsonAttrs(j.Attributes, 0), uint64(j.Start), uint64(j.Time)
	p.noValue = j.Flags&flagNoValue != 0
	if p.kind != histogramPoint {
		switch {
		case j.Double != nil:
			p.value = float64(*j.Double)
		case j.Int != nil:
			p.value = float64(*j.Int)
		default:
			return p, p.noValue
		}
		return p, true
	}
	if j.Sum != nil {
		p.sum, p.hasSum = float64(*j.Sum), true
	}
	for _, c := range j.Counts {
		p.counts = append(p.counts, float64(c))
	}
	for _, b := range j.Bounds {
		p.bounds = append(p.bounds, float64(b))
	}
	return p, true
}
