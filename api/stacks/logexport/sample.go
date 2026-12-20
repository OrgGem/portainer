package logexport

import (
	"regexp"
	"slices"
	"strings"
)

// This fixed Common/Combined prefix is shared by the Go and Vector parsers.
// Keep the request path separate from query parameters, which may be sensitive.
const accessPattern = `^(?P<client_ip>[0-9A-Fa-f:.]+) \S+ \S+ \[[^\]]+\] "(?P<method>[A-Z]+) (?P<path>[^?\s"]+)(?:\?[^\s"]*)? (?P<protocol>HTTP/[0-9.]+)" (?P<status>[0-9]{3}) (?P<bytes>[0-9]+|-)(?: |$)`

var accessLine = regexp.MustCompile(accessPattern)
var sampleQuery = regexp.MustCompile(`\?[^\s"]+`)

func accessFields(line string) (map[string]any, error) {
	parts := accessLine.FindStringSubmatch(line)
	if parts == nil {
		return nil, ErrMalformed
	}
	app := map[string]any{}
	for i, k := range accessLine.SubexpNames() {
		if i > 0 {
			app[k] = parts[i]
		}
	}
	return app, nil
}

// Sample contains only supported scalar paths. Samples never enter a Rule.
type Sample struct {
	Raw     string `json:",omitempty"`
	Parser  string
	Fields  map[string]any
	Limited bool
}

func SampleEvent(e Event, parser string) (Sample, error) {
	requested := parser
	if parser == "text" {
		switch {
		case strings.HasPrefix(strings.TrimSpace(e.Message), "{"):
			parser = "json"
		case accessLine.MatchString(e.Message):
			parser = "access"
		}
	}
	d := Definition{Parser: parser}
	app, err := d.filteredInput(e, nil)
	if err != nil {
		if requested == "text" && parser == "json" {
			parser = "text"
			d.Parser = parser
			app = textFields(e.Message)
		} else {
			return Sample{}, err
		}
	}
	result := Sample{Parser: parser, Fields: map[string]any{}}
	add := func(path string, v any) {
		if sensitive.MatchString(path) {
			return
		}
		switch value := v.(type) {
		case string:
			if len(value) > textSampleLimit {
				result.Limited = true
				return
			}
			// Keep the closing quote when a secret is masked up to the end
			// of a quoted line. The raw output preview removes the pair.
			masked := scalar(value, "string").(string)
			if parser == "text" && path == "message" && len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' && !strings.HasSuffix(masked, `"`) {
				masked += `"`
			}
			if parser == "json" && requested == "text" && masked != value {
				result.Limited = true
			}
			if len(masked) > textSampleLimit {
				result.Limited = true
				return
			}
			v = masked
		case int64:
			if value > 9007199254740991 || value < -9007199254740991 {
				v = scalarText(value)
			}
		case bool, float64, nil:
		default:
			return
		}
		result.Fields[path] = v
	}
	for key, v := range d.eventMetadata(e, app) {
		add(key, v)
	}
	var walk func(string, map[string]any, int)
	walk = func(prefix string, fields map[string]any, depth int) {
		if depth > 5 {
			result.Limited = true
			return
		}
		keys := make([]string, 0, len(fields))
		for key := range fields {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		for _, key := range keys {
			if len(result.Fields) >= 128 {
				result.Limited = true
				return
			}
			if !validKey(key) || sensitive.MatchString(key) {
				result.Limited = true
				continue
			}
			path := prefix + "." + key
			switch child := fields[key].(type) {
			case map[string]any:
				walk(path, child, depth+1)
			case []any:
				result.Limited = true
			default:
				add(path, child)
			}
		}
	}
	walk("app", app, 1)
	// Preserve the line when auto-detection suggests a different parser. Do
	// not restore query parameters or fields omitted from the sample above.
	if requested == "text" && parser != requested && !result.Limited {
		if len(e.Message) <= textSampleLimit && (parser == "access" || !sensitive.MatchString(e.Message)) {
			line := sampleQuery.ReplaceAllString(e.Message, "?[REDACTED]")
			line = assignment.ReplaceAllString(line, "$1=[REDACTED]")
			if len(line) <= textSampleLimit {
				result.Raw = line
			}
		}
		result.Limited = result.Raw == ""
	}
	return result, nil
}
