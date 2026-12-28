package auth

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tuvo1106/ozymandias/internal/selfmetrics"
)

// used reads the per-key counters of one key, by their name after the prefix (and reason).
// Zeros are left out.
func (e *env) used(id int64) map[string]float64 {
	out := map[string]float64{}
	for _, p := range e.reg.Snapshot() {
		name, ok := strings.CutPrefix(p.Name, usagePrefix)
		if !ok || p.Value == 0 || p.Tags[0] != "key_id:"+strconv.FormatInt(id, 10) {
			continue
		}
		if len(p.Tags) > 1 {
			name += "/" + strings.TrimPrefix(p.Tags[1], "reason:")
		}
		out[name] = p.Value
	}
	return out
}

func TestUsage_CountsWhatWasKeptUnderTheKeyThatSentIt(t *testing.T) {
	e := newEnv(t, Limits{})
	one := map[string]string{"X-Ozy-Key": e.newKey(t, Limits{RequestsPerSec: 3, LogBytesPerDay: 1000})}
	two := map[string]string{"X-Ozy-Key": e.newKey(t, Limits{SpansPerSec: 1})}

	for _, c := range []struct {
		hdr    map[string]string
		path   string
		status int
	}{
		{one, "/v1/logs", 202},
		{one, "/v1/logs", 429}, // over the day's bytes: not usage, and gives its request back
		{one, "/v1/fail", 429},
		{one, "/v1/series", 202},
		{one, "/v1/series", 202},
		{one, "/v1/series", 429}, // over the requests
		{two, "/v1/traces", 202},
		{two, "/v1/traces", 429},
		{two, "/v1/logs", 202},
		{two, "/v1/nothing", 405},
	} {
		if w := e.do("POST", c.path, "12345", c.hdr); w.Code != c.status {
			t.Fatalf("%s: %d, want %d", c.path, w.Code, c.status)
		}
	}
	e.do("POST", "/v1/series", "x", map[string]string{"X-Ozy-Key": "ozy_wrong"})

	if got, want := e.used(1), (map[string]float64{"requests": 3, "bytes": 15, "log_bytes": 900, "refused/log_bytes_day": 2, "refused/requests": 1}); !reflect.DeepEqual(got, want) {
		t.Errorf("key 1: %v, want %v", got, want)
	}
	if got, want := e.used(2), (map[string]float64{"requests": 3, "bytes": 15, "spans": 5000, "log_bytes": 900, "refused/spans": 1}); !reflect.DeepEqual(got, want) {
		t.Errorf("key 2: %v, want %v", got, want)
	}
	if e.counter(ReasonRequests) != 1 || e.counter(ReasonLogBytesDay) != 2 || e.counter(ReasonSpans) != 1 || e.counter(ReasonUnauthorized) != 1 {
		t.Error("the totals for all keys no longer add up")
	}
}

// A failed store answers 5xx and the sender sends again: counting both would double it.
func TestUsage_AFailedRequestIsNotUsage(t *testing.T) {
	e := newEnv(t, Limits{})
	hdr := map[string]string{"X-Ozy-Key": e.newKey(t, Limits{})}
	if w := e.do("POST", "/v1/fail", "x", hdr); w.Code != 503 {
		t.Fatal(w.Code)
	}
	if got := e.used(1); len(got) != 0 {
		t.Errorf("%v", got)
	}
}

func TestUsage_AnUndeclaredLengthCountsWhatArrived(t *testing.T) {
	e := newEnv(t, Limits{})
	key := e.newKey(t, Limits{})
	h := e.a.Wrap(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { _, _ = io.Copy(io.Discard, r.Body) }))
	r := httptest.NewRequest("POST", "/v1/series", io.NopCloser(strings.NewReader("1234567")))
	r.ContentLength = -1
	r.Header.Set("X-Ozy-Key", key)
	h.ServeHTTP(httptest.NewRecorder(), r)
	if got := e.used(1)["bytes"]; got != 7 {
		t.Errorf("bytes = %v, want 7", got)
	}
}

func TestUsage_ARevokedKeysSeriesEnd(t *testing.T) {
	e := newEnv(t, Limits{})
	hdr := map[string]string{"X-Ozy-Key": e.newKey(t, Limits{})}
	e.do("POST", "/v1/series", "x", hdr)
	if err := e.keys.Revoke(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	if err := e.keys.Revoke(context.Background(), 1); err != nil {
		t.Fatal("revoking twice:", err)
	}
	rep := selfmetrics.NewReporter(e.reg, 10*time.Second)
	last := map[string]float64{}
	for _, s := range rep.Collect(e.clk.Now()) {
		last[s.Metric] += s.Points[0].Value
	}
	if last[usagePrefix+"requests"] != 1 {
		t.Errorf("the last report lost the request: %v", last)
	}
	for _, s := range rep.Collect(e.clk.Now().Add(10 * time.Second)) {
		if strings.HasPrefix(s.Metric, usagePrefix) {
			t.Errorf("%s %v is still reported", s.Metric, s.Tags)
		}
	}
}

func TestKeyAPI_ListShowsWhereAKeyStands(t *testing.T) {
	e := newEnv(t, Limits{RequestsPerSec: 50})
	limited := e.newKey(t, Limits{LogBytesPerDay: 5000, MaxActiveSeries: 9})
	e.newKey(t, Limits{RequestsPerSec: -1})
	e.newKey(t, Limits{})
	if err := e.keys.Revoke(context.Background(), 3); err != nil {
		t.Fatal(err)
	}
	e.do("POST", "/v1/logs", "x", map[string]string{"X-Ozy-Key": limited})
	p, _ := e.keys.Authenticate(limited)
	p.AdmitSeries("m", []string{"a:1"})
	p.AdmitSeries("m", []string{"a:2"})

	list := func() []keyView {
		var out struct{ Keys []keyView }
		w := e.do("GET", "/api/v1/keys", "", map[string]string{"Authorization": "Bearer hunter2"})
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || len(out.Keys) != 3 {
			t.Fatalf("%v: %s", err, w.Body)
		}
		return out.Keys
	}
	k := list()
	if l := *k[0].EffectiveLimits; l.RequestsPerSec != 50 || l.LogBytesPerDay != 5000 {
		t.Errorf("the default is not applied: %+v", l)
	}
	if pos := *k[0].Position; *pos.LogBytesToday != 900 || *pos.ActiveSeries != 2 {
		t.Errorf("%d log bytes, %d series", *pos.LogBytesToday, *pos.ActiveSeries)
	}
	if k[1].EffectiveLimits.RequestsPerSec != 0 || k[1].Position.LogBytesToday != nil || k[1].Position.ActiveSeries != nil {
		t.Errorf("an unlimited key: %+v %+v", k[1].EffectiveLimits, k[1].Position)
	}
	if k[2].EffectiveLimits != nil || k[2].Position != nil {
		t.Error("a revoked key stands nowhere")
	}
	e.clk.Advance(24 * time.Hour)
	if pos := *list()[0].Position; *pos.LogBytesToday != 0 || *pos.ActiveSeries != 0 {
		t.Errorf("a day later: %d log bytes, %d series", *pos.LogBytesToday, *pos.ActiveSeries)
	}
}
