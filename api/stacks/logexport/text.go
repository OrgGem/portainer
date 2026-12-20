package logexport

import (
	"regexp"
	"slices"
	"strings"
)

// These constant patterns are shared with the managed Vector transform.
// The Docker timestamp remains metadata. An application timestamp is instead
// exposed as app.timestamp in the original spelling, including its timezone.
var (
	textStamp    = regexp.MustCompile(`^\[?(?P<timestamp>[0-9]{4}-[0-9]{2}-[0-9]{2}[T ][0-9]{2}:[0-9]{2}:[0-9]{2}(?:[.,][0-9]+)?(?:Z|[+-][0-9]{2}:?[0-9]{2})?)`)
	textSeverity = regexp.MustCompile(`(?i)(?:^|[ \t\[|])(?P<level>TRACE|DEBUG|INFO|NOTICE|WARN(?:ING)?|ERROR|CRITICAL|FATAL|PANIC)(?:$|[ \t\]:|])`)
	textAddress  = regexp.MustCompile(`(?:^|[ \t])(?P<client_ip>(?:[0-9]{1,3}\.){3}[0-9]{1,3})(?:$|[ \t:])`)
	textPair     = regexp.MustCompile(`(?:^|[ \t,])(?P<key>[A-Za-z_][A-Za-z0-9_.-]{0,63})=(?P<value>"(?:[^"\\\r\n]|\\.)*"|\x27[^\x27\r\n]*\x27|[^"\x27 \t,\r\n]+)`)
	textKey      = strings.NewReplacer(".", "_", "-", "_")
)

const textSampleLimit = 8192

// Samples have no output format. For real exports skip discovery when only
// the original message or Docker metadata is used.
func (d Definition) needsTextFields() bool {
	return d.Filter != nil || len(d.Format.Fields) == 0 || slices.ContainsFunc(d.Format.Fields, func(f Field) bool {
		return f.Enabled && (f.Source == "level" || strings.HasPrefix(f.Source, "app."))
	})
}

// Discover a bounded set of scalar fields without reinterpreting the full
// message. A named pair wins over a heuristic or an earlier duplicate.
func textFields(raw string) map[string]any {
	app := map[string]any{}
	if len(raw) > textSampleLimit {
		return app
	}
	line := assignment.ReplaceAllString(raw, "$1=[REDACTED]")
	for _, pattern := range []*regexp.Regexp{textStamp, textSeverity, textAddress} {
		if m := pattern.FindStringSubmatch(line); m != nil {
			app[pattern.SubexpNames()[1]] = m[1]
		}
	}
	for _, pair := range textPair.FindAllStringSubmatch(line, 64) {
		key := textKey.Replace(pair[1])
		if !validKey(key) || sensitive.MatchString(key) {
			continue
		}
		val := pair[2]
		if val[0] == '"' || val[0] == '\'' {
			val = val[1 : len(val)-1]
		}
		app[key] = val
	}
	return app
}
