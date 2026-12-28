package logpipeline

import (
	"regexp"
	"strings"
)

// sidekiq8 reads the lines of Sidekiq 8's default formatter:
//
//	INFO  2026-12-28T06:05:01.383Z pid=1 tid=20v jid=abc class=HardWorker elapsed=0.046: done
//	INFO  2026-12-28T06:14:37.481Z pid=1 tid=93g context=Job raised exception job={"retry" => true, …}: boom (RuntimeError)
//
// The level is coloured even when the output is a file. After tid comes the job's context: any
// keys, in any order, unquoted, and a value can hold spaces. That is why it is a parser and not a
// pattern: a pattern has to list the keys, and either refuses a line with one it does not know or
// takes the start of the message for one.
type sidekiq8 struct{}

var (
	sidekiqHead        = regexp.MustCompile(`^(?:\x1b\[[0-9;]*m)?([A-Z]+) *(?:\x1b\[0m)? (\d{4}-\S+) pid=(\d+) tid=(\w+)`)
	sidekiqKey         = regexp.MustCompile(`^ (\w+)=`)
	sidekiqValueEnd    = regexp.MustCompile(`: |:$| \w+=`)
	sidekiqTraceparent = regexp.MustCompile(`"traceparent" ?=> ?"[0-9a-f]{2}-([0-9a-f]{32})-`)
	sidekiqJobFields   = map[string]*regexp.Regexp{
		"jid":     regexp.MustCompile(`"jid" ?=> ?"([^"]*)"`),
		"class":   regexp.MustCompile(`"class" ?=> ?"([^"]*)"`),
		"wrapped": regexp.MustCompile(`"wrapped" ?=> ?"([^"]*)"`),
	}
)

func (sidekiq8) name() string { return "sidekiq-8" }

func (sidekiq8) parse(line string, p *parsed) bool {
	head := sidekiqHead.FindStringSubmatch(line)
	if head == nil {
		return false
	}
	rest := line[len(head[0]):]
	context := map[string]string{}
	for {
		k := sidekiqKey.FindStringSubmatch(rest)
		if k == nil {
			break
		}
		rest = rest[len(k[0]):]
		end := -1
		if strings.HasPrefix(rest, "{") {
			end = rubyHashEnd(rest)
		} else if at := sidekiqValueEnd.FindStringIndex(rest); at != nil {
			end = at[0]
		}
		if end < 0 {
			return false
		}
		context[k[1]], rest = rest[:end], rest[end:]
	}
	if !strings.HasPrefix(rest, ":") {
		return false
	}

	fields := make(map[string]any, len(context)+5)
	for k, v := range context {
		if k == "job" && strings.HasPrefix(v, "{") {
			continue // its arguments are the app's data; what identifies the job is read below
		}
		key, val := k, any(v)
		if k == "elapsed" {
			key, val = coerce("elapsed_float", v)
		}
		fields[key] = val
	}
	if job := context["job"]; strings.HasPrefix(job, "{") {
		for _, k := range []string{"jid", "class", "wrapped"} { // wrapped last: ActiveJob's own class
			if v := lastSubmatch(sidekiqJobFields[k], job); v != "" {
				fields[strings.Replace(k, "wrapped", "class", 1)] = v
			}
		}
		if id := lastSubmatch(sidekiqTraceparent, job); id != "" {
			fields["trace_id"] = id
		}
	}
	fields["level"], fields["timestamp"], fields["tid"] = head[1], head[2], head[4]
	_, fields["pid"] = coerce("pid_int", head[3])
	fields["message"] = strings.TrimPrefix(rest[1:], " ")
	if context["context"] == "Job raised exception" {
		fields["level"] = "ERROR" // Sidekiq logs a failed job at INFO
	}
	p.fields = fields
	return true
}

// lastSubmatch takes the last match because a job's arguments are printed before its own keys, and
// can hold keys of the same names.
func lastSubmatch(re *regexp.Regexp, s string) string {
	all := re.FindAllStringSubmatch(s, -1)
	if len(all) == 0 {
		return ""
	}
	return all[len(all)-1][1]
}

// rubyHashEnd returns the index just past the hash that s, a Ruby inspect, starts with, or -1.
func rubyHashEnd(s string) int {
	depth, quoted := 0, false
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case quoted && c == '\\':
			i++
		case c == '"':
			quoted = !quoted
		case quoted:
		case c == '{':
			depth++
		case c == '}':
			if depth--; depth == 0 {
				return i + 1
			}
		}
	}
	return -1
}
