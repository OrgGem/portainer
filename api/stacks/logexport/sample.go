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
			app = nil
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
			if len(value) > 8192 {
				result.Limited = true
				return
			}
			v = scalar(value, "string")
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
	for key, v := range eventMetadata(e, app) {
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
	return result, nil
}
