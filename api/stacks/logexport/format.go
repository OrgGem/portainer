package logexport

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/segmentio/encoding/json"
)

type Event struct {
	Time                                                                             time.Time
	Environment, Stack, Service, ContainerName, ContainerID, Stream, Message, Commit string
}

var sensitive = regexp.MustCompile(`(?i)(password|passwd|token|secret|authorization|api[_-]?key|cookie|private[_-]?key)`)
var assignment = regexp.MustCompile(`(?i)\b(password|passwd|[\w-]*token|secret|authorization|api[_-]?key|cookie|private[_-]?key)["']?\s*[:=]\s*.*`)
var formula = regexp.MustCompile(`^([\t\r\n]|\s*[=+\-@])`)
var ErrMalformed = errors.New("invalid application JSON")
var ErrLimit = errors.New("log export limit exceeded")

// VRL to_string emits decimal notation even for small fractions and large
// integers. Keep integer precision on input and use the same spelling for
// filters, string fields and delimited cells.
func scalarText(v any) string {
	if n, ok := v.(float64); ok {
		return strconv.FormatFloat(n, 'f', -1, 64)
	}
	return fmt.Sprint(v)
}

func scalar(v any, kind string) any {
	switch v.(type) {
	case string, bool, json.Number, int64, float64:
	default:
		return nil
	}
	s := scalarText(v)
	switch kind {
	case "string":
		return assignment.ReplaceAllString(s, "$1=[REDACTED]")
	case "boolean":
		if s == "true" || s == "false" {
			return s == "true"
		}
	case "timestamp":
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return t.UTC().Format("2006-01-02T15:04:05.000Z")
		}
	case "integer", "number":
		if n, err := strconv.ParseFloat(s, 64); err == nil && numeric.MatchString(s) {
			if kind == "number" {
				return n
			}
			if math.Trunc(n) == n && math.Abs(n) <= 9007199254740991 {
				return int64(n)
			}
		}
	}
	return nil
}

var rawLineEscapes = strings.NewReplacer("\r", `\r`, "\n", `\n`)

// Keep one physical line per event. Only remove a matching outer quote
// pair, preserving whitespace and any quotes inside the message.
func unquoteLogValue(value any) any {
	s, ok := value.(string)
	if !ok {
		return value
	}
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		s = s[1 : len(s)-1]
	}
	return s
}

func (f Format) csvLine(values []string) ([]byte, error) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	w.Comma = rune(f.Separator[0])
	if f.Codec == "TSV" {
		w.Comma = '\t'
	}
	if err := w.Write(values); err != nil {
		return nil, err
	}
	w.Flush()
	return buf.Bytes(), w.Error()
}
func (f Format) Header() ([]byte, error) {
	var names []string
	for _, v := range f.Fields {
		if v.Enabled {
			names = append(names, v.Name)
		}
	}
	return f.csvLine(names)
}

func (d Definition) Encode(e Event) ([]byte, error) {
	return d.EncodeWithFilter(e, nil)
}

// Filter before applying output defaults or projecting fields. Neither filtering
// operands nor unselected properties are forwarded to the destination.
func (d Definition) EncodeWithFilter(e Event, engine *FilterEngine) ([]byte, error) {
	app, err := d.filteredInput(e, engine)
	if err != nil {
		return nil, err
	}
	metadata := d.eventMetadata(e, app)
	values := map[string]any{}
	var cells []string
	size := 0
	for _, f := range d.Format.Fields {
		if !f.Enabled {
			continue
		}
		raw := metadata[f.Source]
		if strings.HasPrefix(f.Source, "app.") {
			raw = lookup(app, f.Source)
		}
		if d.Format.Codec == "LOG" {
			raw = unquoteLogValue(raw)
		}
		v := scalar(raw, f.Type)
		if v == nil && f.Default != "" {
			var fallback any = f.Default
			if d.Format.Codec == "LOG" {
				fallback = unquoteLogValue(fallback)
			}
			v = scalar(fallback, f.Type)
		}
		if sensitive.MatchString(f.Source) {
			v = nil
			if f.Type == "string" {
				v = "[REDACTED]"
			}
		}
		s := ""
		if v != nil {
			s = scalarText(v)
		}
		if d.Format.Codec == "LOG" {
			if len(cells) > 0 || f.Type != "string" {
				return nil, ErrInvalid
			}
			s = rawLineEscapes.Replace(s)
		}
		size += len(s)
		if size > 256<<10 {
			return nil, ErrLimit
		}
		values[f.Name] = v
		if _, ok := v.(string); ok && d.Format.Codec != "LOG" && formula.MatchString(s) {
			s = "'" + s
		}
		cells = append(cells, s)
	}
	if d.Format.Codec == "LOG" {
		if len(cells) != 1 {
			return nil, ErrInvalid
		}
		return []byte(cells[0] + "\n"), nil
	}
	if d.Format.Codec == "JSONL" {
		data, err := json.Marshal(values)
		return append(data, '\n'), err
	}
	return d.Format.csvLine(cells)
}

// Apply the same input parsing and admission decision to every destination.
// The auto parser is reserved for unfiltered, mixed text/JSON Loki streams.
func (d Definition) filteredInput(e Event, engine *FilterEngine) (map[string]any, error) {
	var app map[string]any
	if d.Parser == "text" {
		if d.needsTextFields() {
			app = textFields(e.Message)
		}
	} else if d.Parser == "access" {
		var err error
		app, err = accessFields(e.Message)
		if err != nil {
			return nil, err
		}
	} else if d.Parser == "json" || d.Parser == "postgres" {
		if tail, err := json.Parse([]byte(e.Message), &app, json.UseInt64); err != nil || len(tail) != 0 || app == nil {
			return nil, ErrMalformed
		}
		if d.Parser == "postgres" && !postgresStatement(app) {
			return nil, ErrFiltered
		}
	} else if d.Filter != nil {
		return nil, ErrInvalid
	}
	if d.Filter != nil {
		if err := engine.match(d.Filter, app); err != nil {
			return nil, err
		}
	}
	return app, nil
}

func (d Definition) eventMetadata(e Event, app map[string]any) map[string]any {
	var message any = e.Message
	if app != nil && d.Parser != "text" {
		message = app["message"]
	}
	metadata := map[string]any{"timestamp": e.Time.UTC().Format(time.RFC3339Nano), "environment": e.Environment, "container_name": e.ContainerName, "container_id": e.ContainerID, "stream": e.Stream, "message": message, "level": app["level"]}
	if e.Stack != "" {
		metadata["stack"] = e.Stack
		metadata["service"] = e.Service
	}
	if e.Commit != "" {
		metadata["git_commit"] = e.Commit
	}
	return metadata
}
