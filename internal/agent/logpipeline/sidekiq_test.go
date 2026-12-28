package logpipeline

import (
	"strings"
	"testing"
)

const sidekiqPrefix = "INFO  2026-12-28T06:05:01.383Z pid=1 tid=20v"

func TestSidekiq8_IdentifiesTheJobByItsOwnKeysNotItsArguments(t *testing.T) {
	var p parsed
	line := sidekiqPrefix + ` context=Job raised exception job={"args" => [{"class" => "Card", "jid" => "x", "note" => "a \"}\": b"}], "class" => "ChargeJob", "jid" => "abc"}: declined: no funds`
	if !(sidekiq8{}).parse(line, &p) {
		t.Fatal("not parsed")
	}
	if p.fields["class"] != "ChargeJob" || p.fields["jid"] != "abc" || p.fields["message"] != "declined: no funds" {
		t.Fatalf("%v", p.fields)
	}
	if _, ok := p.fields["job"]; ok {
		t.Fatal("the job's arguments must not become an attribute")
	}
}

func FuzzSidekiq8(f *testing.F) {
	for _, s := range []string{": start", " jid=a class=B: done", ` job={"a" => "}"}: x`, " k=", " tags=a b: m", ` job={"\`, ":"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, rest string) {
		var p parsed
		if !(sidekiq8{}).parse(sidekiqPrefix+rest, &p) {
			return
		}
		if msg, ok := p.fields["message"].(string); !ok || !strings.HasSuffix(rest, msg) {
			t.Fatalf("%q: the message %q is not the end of the line", rest, msg)
		}
	})
}
