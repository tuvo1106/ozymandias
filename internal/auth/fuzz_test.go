package auth

import (
	"net/http"
	"testing"
)

// FuzzIngest_OnlyTheRealKeyIsAdmitted: the X-Ozy-Key header is the one thing an unauthenticated client controls
// that decides whether its request is let in. Whatever it holds, only the exact key gets through, and
// anything else is a 401, not a panic or a 500. (net/http trims spaces around a header value on the
// wire; these requests skip the wire, so the value arrives as given.)
func FuzzIngest_OnlyTheRealKeyIsAdmitted(f *testing.F) {
	for _, s := range []string{"", "ozy_", "ozy_wrong", "KEY", "KEY ", " KEY", "KEYKEY", "\x00", "KEY\x00", "Bearer KEY", "\xff\xfe"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, header string) {
		e := newEnv(t, Limits{})
		key := e.newKey(t, Limits{})
		if len(header) >= 3 { // KEY stands for the real key, which differs per run
			for i := 0; i+3 <= len(header); i++ {
				if header[i:i+3] == "KEY" {
					header = header[:i] + key + header[i+3:]
					break
				}
			}
		}
		want := http.StatusUnauthorized
		if header == key {
			want = http.StatusAccepted
		}
		if rec := e.do("POST", "/v1/series", "{}", map[string]string{"X-Ozy-Key": header}); rec.Code != want {
			t.Errorf("header %q: %d, want %d", header, rec.Code, want)
		}
	})
}
