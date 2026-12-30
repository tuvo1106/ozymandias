package metricql

import "slices"

// Vocabulary is every fixed word a query can contain, by position, for the editor's autocomplete.
// The web UI carries a copy (web/src/lib/metricqlVocabulary.json), which a test here compares with
// this function.
type Vocabulary struct {
	// Aggregators, the word before a query's ':'.
	Aggregators []string `json:"aggregators"`
	// Functions, called as name(args).
	Functions []string `json:"functions"`
	// Modifiers, the `.name(…)` chain after a query.
	Modifiers []ModifierWord `json:"modifiers"`
	// RollupMethods, the first argument of .rollup().
	RollupMethods []string `json:"rollup_methods"`
	// FillModes, the first argument of .fill().
	FillModes []string `json:"fill_modes"`
}

// ModifierWord is one modifier, and what its first argument is.
type ModifierWord struct {
	Name string `json:"name"`
	// Argument names the list the first argument comes from —
	// "rollup_methods" or "fill_modes" — or is empty for a modifier that
	// takes none, so an editor knows whether to complete `name()` whole.
	Argument string `json:"argument"`
}

// modifierWords is every modifier [parser.modifier] accepts. The parser
// dispatches with a switch, so this table is the list form of it;
// TestVocabulary_EveryWordParses is what keeps the two in step.
var modifierWords = []ModifierWord{
	{Name: string(ModAsCount)},
	{Name: string(ModAsRate)},
	{Name: string(ModFill), Argument: "fill_modes"},
	{Name: string(ModRollup), Argument: "rollup_methods"},
}

// Words returns the vocabulary, every list sorted.
func Words() Vocabulary {
	aggNames := make([]string, 0, len(aggs))
	for a := range aggs {
		aggNames = append(aggNames, string(a))
	}
	slices.Sort(aggNames)
	sorted := func(s []string) []string {
		out := slices.Clone(s)
		slices.Sort(out)
		return out
	}
	return Vocabulary{
		Aggregators:   aggNames,
		Functions:     FunctionNames(),
		Modifiers:     slices.Clone(modifierWords),
		RollupMethods: sorted(rollupMethods),
		FillModes:     sorted(fillModes),
	}
}
