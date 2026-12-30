package index

import (
	"sort"

	"github.com/tuvo1106/ozymandias/internal/tsdb"
)

// Lookup is the read side of an inverted index. The head and a block each have one, and sharing
// [Select] keeps a query's answer the same when its data moves from one to the other.
type Lookup interface {
	// Postings returns the sorted ids carrying key:value, or nil. The returned
	// slice must not be modified by the caller.
	Postings(key, value string) []uint64
	// TagValues returns the values seen for a tag key. Only wildcard matchers
	// need it, which is why they cost more than exact ones.
	TagValues(key string) []string
	// TagKeys returns the keys in the index, including [MetricName]. Only the
	// metadata queries need it; a matcher always knows its own key.
	TagKeys() []string
	// AllSeries returns every id, sorted: the universe a negative matcher
	// subtracts from when there is no positive matcher to start from.
	AllSeries() []uint64
}

// Select returns the sorted ids of the series in l matching sel. Positive matchers are intersected
// smallest list first, then negative ones subtracted: the complement of a list may be huge.
func Select(l Lookup, sel tsdb.Selector) []uint64 {
	var positive [][]uint64
	// Empty is every series here, unlike [tsdb.Selector.Matches].
	if sel.Metric != "" {
		positive = append(positive, l.Postings(MetricName, sel.Metric))
	}
	var negative []tsdb.Matcher

	for _, m := range sel.Matchers {
		switch m.Type {
		case tsdb.Equal:
			positive = append(positive, l.Postings(m.Key, m.Value))
		case tsdb.Wildcard:
			positive = append(positive, union(l, m.Key, m.Value))
		case tsdb.NotEqual, tsdb.NotWildcard:
			negative = append(negative, m)
		}
	}
	var ids []uint64
	if len(positive) == 0 {
		ids = l.AllSeries()
	} else {
		sort.Slice(positive, func(i, j int) bool { return len(positive[i]) < len(positive[j]) })
		ids = positive[0]
		for _, next := range positive[1:] {
			ids = intersect(ids, next)
			if len(ids) == 0 {
				return nil
			}
		}
	}
	for _, m := range negative {
		switch m.Type {
		case tsdb.NotEqual:
			ids = subtract(ids, l.Postings(m.Key, m.Value))
		case tsdb.NotWildcard:
			ids = subtract(ids, union(l, m.Key, m.Value))
		}
	}
	// ids may alias the index's own slice.
	return append([]uint64(nil), ids...)
}

// union merges the lists of every value of key matching the glob pattern.
func union(l Lookup, key, pattern string) []uint64 {
	var lists [][]uint64
	for _, v := range l.TagValues(key) {
		if tsdb.GlobMatch(pattern, v) {
			lists = append(lists, l.Postings(key, v))
		}
	}
	return merge(lists)
}
