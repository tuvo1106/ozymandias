package openmetrics

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/tuvo1106/ozymandias/internal/sketch"
)

// Bucket is one histogram bucket: observations ≤ UpperBound. Count is cumulative from
// [Family.Histograms], and per bucket from [BucketDeltas].
type Bucket struct {
	UpperBound float64
	Count      float64
}

// Histogram is one series of a histogram family: the samples that share a
// label set once `le` is set aside.
type Histogram struct {
	// Labels are the series' labels without `le`, in the order the first sample wrote them.
	Labels []Label
	// Key is LabelKey of Labels: the series' identity, computed once here
	// for the grouping, so that a caller keeping state per series (the
	// openmetrics check) need not sort and encode the labels again.
	Key string
	// Buckets are cumulative, in ascending UpperBound, ending with +Inf.
	Buckets []Bucket
	// Sum and Count are the `_sum` and `_count` samples, when present.
	Sum, Count       float64
	HasSum, HasCount bool
}

// Histograms groups a histogram family's samples into one Histogram per label set. A missing +Inf
// bucket is rebuilt from `_count`, or else from the largest cumulative count.
func (f *Family) Histograms() ([]Histogram, error) {
	var bucketSfx, sumSfx, countSfx string
	switch f.Type {
	case TypeHistogram:
		bucketSfx, sumSfx, countSfx = "_bucket", "_sum", "_count"
	case TypeGaugeHistogram:
		bucketSfx, sumSfx, countSfx = "_bucket", "_gsum", "_gcount"
	default:
		return nil, fmt.Errorf("openmetrics: %s is a %s, not a histogram", f.Name, f.Type)
	}
	var out []*Histogram
	byKey := map[string]*Histogram{}
	get := func(labels []Label) *Histogram {
		key := LabelKey(labels, "le")
		h := byKey[key]
		if h == nil {
			h = &Histogram{Key: key}
			for _, l := range labels {
				if l.Name != "le" {
					h.Labels = append(h.Labels, l)
				}
			}
			byKey[key] = h
			out = append(out, h)
		}
		return h
	}
	for i := range f.Samples {
		s := &f.Samples[i]
		switch s.Name {
		case f.Name + bucketSfx:
			le, ok := s.Label("le")
			if !ok {
				return nil, fmt.Errorf("openmetrics: %s: a bucket without an le label", s.Name)
			}
			ub, err := strconv.ParseFloat(le, 64)
			if err != nil || math.IsNaN(ub) {
				return nil, fmt.Errorf("openmetrics: %s: le=%q is not a number", s.Name, le)
			}
			h := get(s.Labels)
			h.Buckets = append(h.Buckets, Bucket{UpperBound: ub, Count: s.Value})
		case f.Name + sumSfx:
			h := get(s.Labels)
			h.Sum, h.HasSum = s.Value, true
		case f.Name + countSfx:
			h := get(s.Labels)
			h.Count, h.HasCount = s.Value, true
		}
	}
	res := make([]Histogram, 0, len(out))
	for _, h := range out {
		sort.Slice(h.Buckets, func(i, j int) bool { return h.Buckets[i].UpperBound < h.Buckets[j].UpperBound })
		for i := 1; i < len(h.Buckets); i++ {
			if h.Buckets[i].UpperBound == h.Buckets[i-1].UpperBound {
				return nil, fmt.Errorf("openmetrics: %s%s: two buckets with le=%q",
					f.Name, bucketSfx, strconv.FormatFloat(h.Buckets[i].UpperBound, 'g', -1, 64))
			}
		}
		if n := len(h.Buckets); n > 0 && !math.IsInf(h.Buckets[n-1].UpperBound, 1) {
			total := h.Count
			if !h.HasCount {
				for _, b := range h.Buckets {
					total = math.Max(total, b.Count)
				}
			}
			h.Buckets = append(h.Buckets, Bucket{UpperBound: math.Inf(1), Count: total})
		}
		res = append(res, *h)
	}
	return res, nil
}

// LabelKey is a label set's identity, whatever the order, without the label named skip. Names and
// values are length-prefixed: a value may hold any byte, so a separator could be forged.
func LabelKey(labels []Label, skip string) string {
	ls := make([]Label, 0, len(labels))
	for _, l := range labels {
		if l.Name != skip {
			ls = append(ls, l)
		}
	}
	slices.SortFunc(ls, func(a, b Label) int {
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return strings.Compare(a.Value, b.Value)
	})
	var b strings.Builder
	for _, l := range ls {
		b.WriteString(strconv.Itoa(len(l.Name)))
		b.WriteByte(':')
		b.WriteString(l.Name)
		b.WriteString(strconv.Itoa(len(l.Value)))
		b.WriteByte(':')
		b.WriteString(l.Value)
	}
	return b.String()
}

// BucketDeltas returns what happened between two scrapes of a histogram, per bucket, in cur's
// order. Without prev it returns nil: how much of cur is new cannot be known.
//
// If any count fell or the bounds changed, the target restarted, and cur itself is the delta
// (reset). Counts are taken against the running maximum, since a scrape can catch buckets that dip.
func BucketDeltas(prev, cur []Bucket) (deltas []Bucket, reset bool) {
	if prev == nil {
		return nil, false
	}
	cum := make([]Bucket, len(cur))
	copy(cum, cur)
	if len(prev) != len(cur) {
		reset = true
	}
	for i := 0; !reset && i < len(cur); i++ {
		if prev[i].UpperBound != cur[i].UpperBound || cur[i].Count < prev[i].Count {
			reset = true
		}
	}
	if !reset {
		for i := range cum {
			cum[i].Count -= prev[i].Count
		}
	}
	return decumulate(cum), reset
}

// decumulate turns cumulative counts into per-bucket ones, against the
// running maximum (see [BucketDeltas]).
func decumulate(cum []Bucket) []Bucket {
	out := make([]Bucket, len(cum))
	running := 0.0
	for i, b := range cum {
		next := math.Max(running, b.Count)
		out[i] = Bucket{UpperBound: b.UpperBound, Count: next - running}
		running = next
	}
	return out
}

// Subdivisions is how many equal-width points ToSketch spreads one bucket's count over.
const Subdivisions = 16

// ErrNoFiniteBucket is returned by ToSketch when observations landed only in the +Inf bucket of a
// histogram with no finite bound: there is no value at all to put them at.
var ErrNoFiniteBucket = errors.New("openmetrics: observations only in +Inf, with no finite bucket to place them at")

// ToSketch adds per-bucket counts to s, so that a Prometheus histogram answers the same pXX
// queries. Each bucket's observations are spread evenly, the assumption histogram_quantile() makes
// too, so a quantile is only as good as its bucket is narrow.
//
// As there, the first bucket starts at 0 if its bound is positive, and the +Inf bucket's count sits
// at the largest finite bound: a p99 there reads "at least this".
func ToSketch(deltas []Bucket, s *sketch.Sketch) error {
	lower := math.Inf(-1)
	for i, b := range deltas {
		if math.IsNaN(b.UpperBound) || math.IsNaN(b.Count) || math.IsInf(b.Count, 0) || b.Count < 0 {
			return fmt.Errorf("openmetrics: bucket %d (le=%v, count=%v) is not usable", i, b.UpperBound, b.Count)
		}
		if i > 0 && b.UpperBound <= deltas[i-1].UpperBound {
			return fmt.Errorf("openmetrics: buckets are not in ascending order at le=%v", b.UpperBound)
		}
		if b.Count > 0 {
			if err := addBucket(s, lower, b.UpperBound, b.Count, i == 0); err != nil {
				return err
			}
		}
		lower = b.UpperBound
	}
	return nil
}

func addBucket(s *sketch.Sketch, lower, upper, n float64, first bool) error {
	switch {
	case math.IsInf(upper, 1):
		if math.IsInf(lower, -1) {
			return ErrNoFiniteBucket
		}
		return s.AddWithCount(lower, n)
	case first && upper <= 0:
		return s.AddWithCount(upper, n)
	case first:
		lower = 0
	}
	w := (upper - lower) / Subdivisions
	for k := range Subdivisions {
		if err := s.AddWithCount(lower+(float64(k)+0.5)*w, n/Subdivisions); err != nil {
			return err
		}
	}
	return nil
}
