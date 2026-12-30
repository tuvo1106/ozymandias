package metricql

import (
	"slices"
	"strings"
)

// Walk calls fn on n and on every node beneath it, parents first. A query's filter and modifiers
// are not Nodes, so a [Query] is a leaf.
func Walk(n Node, fn func(Node)) {
	if n == nil {
		return
	}
	fn(n)
	switch v := n.(type) {
	case *Unary:
		Walk(v.X, fn)
	case *Binary:
		Walk(v.Left, fn)
		Walk(v.Right, fn)
	case *Call:
		for _, a := range v.Args {
			Walk(a, fn)
		}
	}
}

// Variables returns the template variables an expression references, without the `$`, lower-cased
// as the lexer does, unique and sorted. A dashboard is checked against it when saved.
func Variables(n Node) []string {
	var out []string
	Walk(n, func(node Node) {
		q, ok := node.(*Query)
		if !ok {
			return
		}
		for _, m := range q.Filter {
			if m.Var != "" {
				out = append(out, strings.ToLower(m.Var))
			}
		}
	})
	slices.Sort(out)
	return slices.Compact(out)
}
