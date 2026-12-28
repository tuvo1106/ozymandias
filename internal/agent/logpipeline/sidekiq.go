package logpipeline

import (
	"regexp"
	"strings"
)

// sidekiqParser reads the lines of Sidekiq's default formatter, in both of its layouts:
//
//	INFO  2026-12-28T06:05:01.383Z pid=1 tid=20v jid=abc class=HardWorker elapsed=0.046: done      (8)
//	2026-10-04T12:00:01.480Z pid=1 tid=gx4 class=HardWorker jid=abc elapsed=0.48 INFO: done        (before 8)
//	INFO  2026-12-28T06:14:37.481Z pid=1 tid=93g context=Job raised exception job={"retry" => true, …}: boom
//
// Version 8 colours the level even when the output is a file. After tid comes the job's context:
// any keys, in any order, unquoted, and a value can hold spaces. That is why it is a parser and
// not a pattern: a pattern has to list the keys, and either refuses a line with one it does not
// know or takes the start of the message for one.
//
// A failed job is logged with its whole payload. Its arguments are the app's data, so the payload
// is never kept, only what identifies the job. That includes a payload that cannot be read: such a
// line is reported as cut short, not handed back to be stored as it came.
type sidekiqParser struct{}

const sidekiqCut = "(line cut short inside the job's payload, which is not kept)"

var (
	sidekiqHead        = regexp.MustCompile(`^(?:(?:\x1b\[[0-9;]*m)?([A-Z]+) *(?:\x1b\[0m)? )?(\d{4}-\S+) pid=(\d+) tid=(\w+)`)
	sidekiqKey         = regexp.MustCompile(`^ ([\w.-]+)=`)
	sidekiqValueEnd    = regexp.MustCompile(`: |:$| [\w.-]+=`)
	sidekiqOldValueEnd = regexp.MustCompile(` (?:DEBUG|INFO|WARN|ERROR|FATAL|UNKNOWN|ANY):| [\w.-]+=`)
	sidekiqOldLevel    = regexp.MustCompile(`^ ([A-Z]+):`)
	sidekiqPayload     = regexp.MustCompile(` job(?:str)?=`)
	sidekiqLatePayload = regexp.MustCompile(`(?:^|\W)job(?:str)?=`)
	sidekiqLateContext = regexp.MustCompile(`(?:^|\W)context=`)
	sidekiqTraceparent = regexp.MustCompile(`^[0-9a-f]{2}-([0-9a-f]{32})-`)
)

func (sidekiqParser) name() string { return "sidekiq" }

func (sidekiqParser) parse(line string, p *parsed) bool {
	head := sidekiqHead.FindStringSubmatch(line)
	if head == nil {
		return false
	}
	level, valueEnd := head[1], sidekiqValueEnd
	if level == "" {
		valueEnd = sidekiqOldValueEnd
	}
	rest := line[len(head[0]):]
	fields := map[string]any{}
	var job map[string]string
	cut := false
	// unread is the answer for a line that does not parse from here on.
	unread := func() bool {
		cut = sidekiqPayload.MatchString(line)
		return cut
	}
	for !cut {
		k := sidekiqKey.FindStringSubmatch(rest)
		if k == nil {
			break
		}
		rest = rest[len(k[0]):]
		if k[1] == "job" || k[1] == "jobstr" {
			own, end := map[string]string(nil), -1
			if strings.HasPrefix(rest, "{") {
				own, end = topLevelStrings(rest)
			}
			if k[1] == "job" {
				job = own
			}
			cut, rest = end < 0, rest[max(end, 0):]
			continue
		}
		at := valueEnd.FindStringIndex(rest)
		if at == nil {
			if !unread() {
				return false
			}
			break
		}
		if sidekiqLatePayload.MatchString(rest[:at[0]]) {
			cut = true
			break
		}
		key, val := k[1], any(rest[:at[0]])
		if key == "elapsed" {
			key, val = coerce("elapsed_float", rest[:at[0]])
		}
		fields[key], rest = val, rest[at[0]:]
	}
	message, failed := sidekiqCut, fields["context"] != nil // only the error handler sets context=
	if !cut && level == "" {
		if m := sidekiqOldLevel.FindStringSubmatch(rest); m != nil {
			level, rest = m[1], rest[len(m[0])-1:]
		}
	}
	switch {
	case cut:
	case level != "" && strings.HasPrefix(rest, ":"):
		message = strings.TrimPrefix(rest[1:], " ")
		// A context value with ": " in it ends the context early and leaves the payload here. Only
		// that handler writes one; otherwise "job=" is the app's own text.
		failed = failed || sidekiqLateContext.MatchString(message)
		if at := sidekiqLatePayload.FindStringIndex(message); failed && at != nil {
			message = message[:at[0]] + sidekiqCut
		}
	case !unread():
		return false
	}

	for _, k := range []string{"jid", "class"} {
		if v := job[k]; v != "" {
			fields[k] = v
		}
	}
	if v := job["wrapped"]; v != "" { // ActiveJob's own class; "class" is then Sidekiq's wrapper
		fields["class"] = v
	}
	// The payload has the enqueuer's trace. The context, if it has one, has the job's.
	_, own := normalizeTraceID(fields["trace_id"], false)
	_, ownDD := normalizeTraceID(fields["dd.trace_id"], true)
	if !own && !ownDD {
		if tp := sidekiqTraceparent.FindStringSubmatch(job["traceparent"]); tp != nil {
			fields["trace_id"] = tp[1]
		}
	}
	if failed || level == "" {
		level = "ERROR" // version 8 logs it at INFO
	}
	fields["level"], fields["timestamp"], fields["tid"], fields["message"] = level, head[2], head[4], message
	_, fields["pid"] = coerce("pid_int", head[3])
	p.fields = fields
	return true
}

// topLevelStrings reads the hash that s starts with, as Ruby's inspect or JSON. It returns the
// hash's own string values by key, not those of anything nested in it, and the index just past the
// hash, or -1 if it does not end.
func topLevelStrings(s string) (map[string]string, int) {
	out := map[string]string{}
	depth, start, key, isValue := 0, -1, "", false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if start >= 0 { // in a string
			switch c {
			case '\\':
				i++
			case '"':
				if text := s[start:i]; depth == 1 && isValue {
					out[key] = text
				} else if depth == 1 {
					key = text
				}
				start = -1
			}
			continue
		}
		switch c {
		case '"':
			start = i + 1
		case '{', '[':
			depth++
		case '}', ']':
			if depth--; depth == 0 {
				return out, i + 1
			}
		case '>', ':':
			isValue = isValue || depth == 1
		case ',':
			if depth == 1 {
				isValue = false
			}
		}
	}
	return out, -1
}
