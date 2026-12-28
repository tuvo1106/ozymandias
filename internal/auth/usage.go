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
// It counts what the limits charge and keep. A request answered 429 or 5xx is not usage:
// its data was not stored and the sender will send it again.
type usage struct {
	requests, bytes, spans, logBytes *selfmetrics.Counter
	refused                          map[string]*selfmetrics.Counter // by reason
}

const usagePrefix = "ozy.intake.key."

// keyReasons are the refusals that have a key to blame; "unauthorized" has none.
var keyReasons = [...]string{ReasonRequests, ReasonBytes, ReasonSpans, ReasonLogBytesDay, ReasonSeriesPerMetric, ReasonSeriesTotal}

func newUsage(reg *selfmetrics.Registry, id int64) *usage {
	if reg == nil {
		return nil
	}
	tag := usageTag(id)
	u := &usage{
		requests: reg.Counter(usagePrefix+"requests", tag),
		bytes:    reg.Counter(usagePrefix+"bytes", tag),
		spans:    reg.Counter(usagePrefix+"spans", tag),
		logBytes: reg.Counter(usagePrefix+"log_bytes", tag),
		refused:  map[string]*selfmetrics.Counter{},
	}
	for _, r := range keyReasons {
		u.refused[r] = reg.Counter(usagePrefix+"refused", tag, "reason:"+r)
	}
	return u
}

// releaseUsage lets a revoked key's series end after their last report.
func releaseUsage(reg *selfmetrics.Registry, id int64) {
	if reg == nil {
		return
	}
	tag := usageTag(id)
	for _, m := range [...]string{"requests", "bytes", "spans", "log_bytes"} {
		reg.Release(usagePrefix+m, tag)
	}
	for _, r := range keyReasons {
		reg.Release(usagePrefix+"refused", tag, "reason:"+r)
	}
}

func usageTag(id int64) string { return "key_id:" + strconv.FormatInt(id, 10) }

// add counts one request that was kept. bytes is what arrived, which differs from what was
// charged when the sender did not declare a length.
func (u *usage) add(c *charge, bytes int64) {
	if u == nil {
		return
	}
	u.requests.Inc()
	u.bytes.Add(bytes)
	u.spans.Add(int64(c.spans))
	u.logBytes.Add(int64(c.logBytes))
}

// refuse counts one refusal under the key's name and in the total for all keys.
func (p *Principal) refuse(reason string) {
	p.rej.Inc(reason)
	if p.use != nil {
		if c := p.use.refused[reason]; c != nil {
			c.Inc()
		}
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

// Standing returns a live key's limits, with the server's defaults applied (0 is
// unlimited), and its position. ok is false for a revoked or unknown key.
func (k *Keyring) Standing(id int64) (l Limits, pos Position, ok bool) {
	k.mu.RLock()
	defer k.mu.RUnlock()
	for _, e := range k.byHash {
		if e.principal.ID == id && !e.revoked {
			return e.principal.limits, e.principal.position(), true
		}
	}
	return Limits{}, Position{}, false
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
