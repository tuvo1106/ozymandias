package agenttags

import (
	"slices"

	"github.com/tuvo1106/ozymandias/pkg/wire"
)

// Normalize returns the agent's global tags as Decorate expects them:
// normalized, with any that cannot be sent left out. Config validation refuses such a tag first;
// this is the backstop for a caller that skipped it, and the one place both the aggregator and the
// scheduler get the list from, so the two cannot clean it differently.
func Normalize(tags []string) []string {
	var out []string
	for _, t := range tags {
		if n, ok := wire.NormalizeTag(t); ok {
			out = append(out, n)
		}
	}
	return out
}

// Decorate adds the agent's global tags and host tag to tags, sorted and capped at
// wire.MaxTagsPerPoint. A series that has its own host tag keeps it: it is about another machine.
// dropped is how many the cap removed.
//
// It may reorder and append to tags in place, so the caller must own the slice.
func Decorate(tags, agentTags []string, hostTag string) (out []string, dropped int) {
	out = append(tags, agentTags...)
	if hostTag != "" && !wire.HasTagKey(out, "host") {
		out = append(out, hostTag)
	}
	out = wire.CanonicalTags(out)
	if len(out) > wire.MaxTagsPerPoint {
		dropped = len(out) - wire.MaxTagsPerPoint
		out = out[:wire.MaxTagsPerPoint]
	}
	return slices.Clip(out), dropped
}

// DecorateKeeping is Decorate for a series with keep tags, which say whose it is (instance,
// container, replica). The cap trims own, the source's tags, first: two series that differ only in
// a dropped replica tag would collide.
func DecorateKeeping(own, keep, agentTags []string, hostTag string) (out []string, dropped int) {
	if len(keep) == 0 || len(own)+len(keep)+len(agentTags)+1 <= wire.MaxTagsPerPoint {
		return Decorate(append(own, keep...), agentTags, hostTag)
	}
	fixed := make([]string, 0, len(keep)+len(agentTags)+2)
	fixed = append(append(fixed, keep...), agentTags...)
	for _, t := range own {
		if k, _ := wire.SplitTag(t); k == "host" {
			fixed = append(fixed, t)
		}
	}
	if hostTag != "" && !wire.HasTagKey(fixed, "host") {
		fixed = append(fixed, hostTag)
	}
	fixed = wire.CanonicalTags(fixed)
	if len(fixed) > wire.MaxTagsPerPoint {
		dropped = len(fixed) - wire.MaxTagsPerPoint
		fixed = fixed[:wire.MaxTagsPerPoint]
	}
	in := make(map[string]bool, len(fixed))
	for _, t := range fixed {
		in[t] = true
	}
	var rest []string
	for _, t := range wire.CanonicalTags(slices.Clone(own)) {
		if !in[t] {
			rest = append(rest, t)
		}
	}
	if room := wire.MaxTagsPerPoint - len(fixed); len(rest) > room {
		dropped += len(rest) - room
		rest = rest[:room]
	}
	return wire.CanonicalTags(append(fixed, rest...)), dropped
}

// ExportClashes renames an own tag to exported_<key> when a keep or agent tag has the same key and
// another value, as Prometheus does, or a group-by would count the series twice. host is left
// alone. One that the longer key makes unsendable is dropped and counted. own is rewritten in
// place.
//
// It is for checks, whose own tags are whatever a scraped page said.
func ExportClashes(own, keep, agentTags []string) (out []string, dropped int) {
	return exportClashes(own, append(slices.Clip(keep), agentTags...))
}

func exportClashes(own, keep []string) (out []string, dropped int) {
	if len(keep) == 0 || len(own) == 0 {
		return own, 0
	}
	keys := make(map[string]bool, len(keep))
	same := make(map[string]bool, len(keep))
	for _, t := range keep {
		k, _ := wire.SplitTag(t)
		keys[k], same[t] = true, true
	}
	out = own[:0]
	for _, t := range own {
		if k, v := wire.SplitTag(t); k != "host" && keys[k] && !same[t] {
			n, ok := wire.NormalizeTag(wire.JoinTag("exported_"+k, v))
			if !ok {
				dropped++
				continue
			}
			t = n
		}
		out = append(out, t)
	}
	return out, dropped
}
