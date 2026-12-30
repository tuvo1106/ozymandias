package docker

import "sync"

// DefaultMaxContainerNames is the cap the agent applies unless configured:
// well above any stack of named services (a compose project is tens), low
// enough that a daemon of generated names stops at a few hundred series per
// container metric instead of growing without bound.
const DefaultMaxContainerNames = 200

// OverflowName is the container_name a container gets when the agent has
// already admitted as many distinct names as [NameCap] allows.
const OverflowName = "other"

// NameCap bounds the distinct container_name values of one agent, folding the rest into
// [OverflowName]: each unnamed `docker run` mints a new name, and a tag value is a series.
//
// A name once admitted stays for the life of the process, since one that flipped to "other" would
// split its series. Giving a dead name's slot to a new one would bound nothing.
//
// A nil *NameCap and a limit of zero are unlimited. Safe for concurrent use.
type NameCap struct {
	max    int
	onFold func()

	mu       sync.Mutex
	admitted map[string]struct{}
}

// NewNameCap returns a cap of max distinct names. onFold, if set, is called once per container the
// cap folds (not per name), so it counts what the cap is costing.
func NewNameCap(max int, onFold func()) *NameCap {
	return &NameCap{max: max, onFold: onFold, admitted: make(map[string]struct{})}
}

// Admit returns name if it is admitted, else [OverflowName].
func (c *NameCap) Admit(name string) string {
	if c == nil || c.max <= 0 {
		return name
	}
	c.mu.Lock()
	_, ok := c.admitted[name]
	if !ok && len(c.admitted) < c.max {
		c.admitted[name] = struct{}{}
		ok = true
	}
	c.mu.Unlock()
	if ok {
		return name
	}
	if c.onFold != nil {
		c.onFold()
	}
	return OverflowName
}
