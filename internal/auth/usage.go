package auth

import (
	"io"
	"strconv"

	"github.com/tuvo1106/ozymandias/internal/selfmetrics"
)

// usage counts what one key sent, as ozyd's own metrics tagged with the key's id: history
// then comes from the metric store, like everything else, and survives a restart. The id
// and not the name, because a name is any text, may repeat, and is looked up at display.
// Only the admin makes keys, so a sender cannot make series here.
//
// A request is usage when it was accepted. One answered 429 or 5xx is not: it will be sent
// again. One answered with another 4xx is invalid: nothing was stored, and nothing will be.
type usage struct {
	requests, bytes, spans, logBytes *selfmetrics.Counter
	refused                          *selfmetrics.Counter // by a limit; why is in ozy.intake.rejected
	invalid                          *selfmetrics.Counter
}

const usagePrefix = "ozy.intake.key."

func newUsage(reg *selfmetrics.Registry, id int64) *usage {
	if reg == nil {
		return nil
	}
	c := func(name string) *selfmetrics.Counter { return reg.Counter(usagePrefix+name, usageTag(id)) }
	return &usage{c("requests"), c("bytes"), c("spans"), c("log_bytes"), c("refused"), c("invalid")}
}

// releaseUsage lets a revoked key's series end after their last report.
func releaseUsage(reg *selfmetrics.Registry, id int64) {
	if reg == nil {
		return
	}
	for _, m := range [...]string{"requests", "bytes", "spans", "log_bytes", "refused", "invalid"} {
		reg.Release(usagePrefix+m, usageTag(id))
	}
}

func usageTag(id int64) string { return "key_id:" + strconv.FormatInt(id, 10) }

// add counts one answered request. bytes is what arrived, which differs from what was charged
// when the sender did not declare a length.
func (u *usage) add(status int, c *charge, bytes int64) {
	switch {
	case u == nil:
	case status >= 400:
		u.invalid.Inc()
	default:
		u.requests.Inc()
		u.bytes.Add(bytes)
		u.spans.Add(int64(c.spans))
		u.logBytes.Add(int64(c.logBytes))
	}
}

// refuse counts one refusal under the key and in the total for all keys.
func (p *Principal) refuse(reason string) {
	p.rej.Inc(reason)
	if p.use != nil {
		p.use.refused.Inc()
	}
}

// countingBody counts the bytes read from a request body.
type countingBody struct {
	io.ReadCloser
	n int64
}

func (c *countingBody) Read(p []byte) (int, error) {
	n, err := c.ReadCloser.Read(p)
	c.n += int64(n)
	return n, err
}

// Position is where a key stands against the two limits that fill up instead of refilling.
// A field is nil when the key has no such limit, because then nothing is counted.
type Position struct {
	LogBytesToday *int64 `json:"log_bytes_today"`
	ActiveSeries  *int   `json:"active_series"`
}

// live returns the principals of the keys that still work, by id. Asking them where they
// stand happens after, without the keyring's lock: it can walk a million series, and every
// ingest request needs that lock.
func (k *Keyring) live() map[int64]*Principal {
	k.mu.RLock()
	defer k.mu.RUnlock()
	out := make(map[int64]*Principal, len(k.byHash))
	for _, e := range k.byHash {
		if !e.revoked {
			out[e.principal.ID] = e.principal
		}
	}
	return out
}

func (p *Principal) position() Position {
	var pos Position
	now := p.clk.Now()
	if p.logBytes != nil {
		n := p.logBytes.today(now)
		pos.LogBytesToday = &n
	}
	if p.series != nil {
		n := p.series.active(now)
		pos.ActiveSeries = &n
	}
	return pos
}
