package logpipeline

import (
	"fmt"
	"strings"
	"testing"
)

const (
	sidekiqPrefix = "INFO  2026-12-28T06:05:01.383Z pid=1 tid=20v"
	traceA        = "7a83d7a4dd1c032f7253c5fba69a0af9"
	traceB        = "b3ced76b33457da8ab419232f34dd6ce"
)

func parseSidekiq(t *testing.T, line string) map[string]any {
	t.Helper()
	var p parsed
	if !(sidekiqParser{}).parse(line, &p) {
		t.Fatalf("not parsed: %s", line)
	}
	return p.fields
}

func TestSidekiq_AFailedJobIsIdentifiedByItsOwnKeysAndItsArgumentsAreNotKept(t *testing.T) {
	args := `"args" => [{"class" => "Card", "jid" => "x", "wrapped" => "gift", "traceparent" => "00-` + traceB + `-1-01", "note" => "a \"}\": b"}]`
	for name, tc := range map[string]struct{ line, class, message string }{
		"ActiveJob":    {` context=Job raised exception job={"wrapped" => "SmsJob", ` + args + `, "class" => "Wrapper", "jid" => "abc"}: declined: no funds`, "SmsJob", "declined: no funds"},
		"class first":  {` context=Job raised exception job={"class" => "SmsJob", ` + args + `, "retry" => true, "jid" => "abc"}: boom`, "SmsJob", "boom"},
		"jobstr":       {` context=Job raised exception job={"class" => "SmsJob", "jid" => "abc"} jobstr={"class":"SmsJob","args":["Card"]}: boom`, "SmsJob", "boom"},
		"after a cut":  {` context=Job raised exception job={"class" => "SmsJob", ` + args + `, "jid" => "abc"}`, "SmsJob", sidekiqCut},
		"next key cut": {` context=Job raised exception job={"class" => "SmsJob", ` + args + `, "jid" => "abc"} jobs`, "SmsJob", sidekiqCut},
		"cut short":    {` context=Job raised exception job={"class" => "SmsJob", "jid" => "abc", ` + args[:len(args)-9], "SmsJob", sidekiqCut},
	} {
		t.Run(name, func(t *testing.T) {
			f := parseSidekiq(t, sidekiqPrefix+tc.line)
			if f["class"] != tc.class || f["jid"] != "abc" || f["message"] != tc.message || f["level"] != "ERROR" {
				t.Fatalf("%v", f)
			}
			if f["trace_id"] != nil || strings.Contains(fmt.Sprint(f), "Card") {
				t.Fatalf("something was taken from the arguments: %v", f)
			}
		})
	}
}

func TestSidekiq_AnUnreadablePayloadIsNotKept(t *testing.T) {
	for _, rest := range []string{
		` context=Invalid JSON for job jobstr=["Card","+15555550123": unexpected end of input`,
		` context=Invalid JSON for job jobstr=Card`,
		` tags=a job=Card: x`,
		` weird job=Card`,
		` tags=a: b context=Job raised exception job={"args" => ["Card"]}: boom`,
		` tags=job={"args" => ["Card"]}: boom`,
		` context=Failed: twice jobstr=Card,+15555550123: unexpected token`,
		` context=Failed: twice job={"args" => ["Card"]}: boom`,
	} {
		f := parseSidekiq(t, sidekiqPrefix+rest)
		if !strings.HasSuffix(f["message"].(string), sidekiqCut) || strings.Contains(fmt.Sprint(f), "Card") {
			t.Errorf("%s: %v", rest, f)
		}
		if strings.Contains(rest, "context=") && f["level"] != "ERROR" {
			t.Errorf("%s: level %v", rest, f["level"])
		}
	}
}

func TestSidekiq_AMessageMaySayJob(t *testing.T) {
	const text = "retrying job=[nightly] failed: disk full"
	if f := parseSidekiq(t, sidekiqPrefix+" jid=a class=Sync: "+text); f["message"] != text || f["class"] != "Sync" {
		t.Fatalf("%v", f)
	}
}

func TestSidekiq_TheJobsOwnTraceWinsOverItsEnqueuers(t *testing.T) {
	job := ` context=Job raised exception job={"class" => "A", "traceparent" => "00-` + traceB + `-638d936897963cb7-01"}: boom`
	if f := parseSidekiq(t, sidekiqPrefix+job); f["trace_id"] != traceB {
		t.Fatalf("%v", f)
	}
	if f := parseSidekiq(t, sidekiqPrefix+" dd.trace_id=1234567890"+job); f["trace_id"] != nil {
		t.Fatalf("%v", f)
	}
	if f := parseSidekiq(t, sidekiqPrefix+" trace_id="+strings.Repeat("0", 32)+job); f["trace_id"] != traceB {
		t.Fatalf("%v", f)
	}
	if f := parseSidekiq(t, sidekiqPrefix+" trace_id="+traceA+job); f["trace_id"] != traceA {
		t.Fatalf("%v", f)
	}
}

func FuzzSidekiq(f *testing.F) {
	for _, s := range []string{": start", " jid=a class=B: done", ` job={"a" => "}"}: x`, " k=", " tags=a b: m", ` job={"\`, ":", " jid=a INFO: x", ` context=a: job={"args"}: x`, ` k=job={: x`, ` tags=a: b context=c job=d: x`} {
		f.Add(s, true)
		f.Add(s, false)
	}
	f.Fuzz(func(t *testing.T, rest string, v8 bool) {
		prefix := sidekiqPrefix
		if !v8 {
			prefix = strings.TrimPrefix(prefix, "INFO  ")
		}
		var p parsed
		if !(sidekiqParser{}).parse(prefix+rest, &p) {
			if strings.Contains(rest, " job=") {
				t.Fatalf("%q would be stored as it came", rest)
			}
			return
		}
		msg, ok := p.fields["message"].(string)
		if !ok || !strings.HasSuffix(msg, sidekiqCut) && !strings.HasSuffix(rest, msg) {
			t.Fatalf("%q: the message %q is not the end of the line", rest, msg)
		}
		failure := p.fields["context"] != nil || strings.Contains(" "+msg, " context=")
		for k, v := range p.fields {
			s, _ := v.(string)
			if k == "message" && !failure {
				continue
			}
			if strings.Contains(" "+s, " job=") || strings.Contains(" "+s, " jobstr=") {
				t.Fatalf("%q: %s keeps a payload: %q", rest, k, s)
			}
		}
	})
}
