package networkmaps

import (
	"errors"
	"io"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	portainer "github.com/portainer/portainer/api"
	"github.com/segmentio/encoding/json"
)

// Body is a versioned set of operator annotations. Docker resources are
// referenced by environment and immutable ID, never by display name.
type Body struct {
	Version        int                    `json:"version"`
	Name           string                 `json:"name"`
	EnvironmentIDs []portainer.EndpointID `json:"environmentIds"`
	Devices        []device               `json:"devices"`
	Links          []cable                `json:"links"`
	Positions      map[string]point       `json:"positions"`
}

type device struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	ParentID string `json:"parentId"`
	Note     string `json:"note"`
	Ports    []port `json:"ports"`
}

type port struct {
	Name string `json:"name"`
	VLAN int    `json:"vlan"`
}

type cable struct {
	ID       string `json:"id"`
	From     string `json:"from"`
	To       string `json:"to"`
	FromPort string `json:"fromPort"`
	ToPort   string `json:"toPort"`
	Kind     string `json:"kind"`
	Label    string `json:"label"`
	VLAN     int    `json:"vlan"`
}

type point struct {
	X int `json:"x"`
	Y int `json:"y"`
}

var (
	manualID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,64}$")
	dockerID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,128}$")
	errShape = errors.New("invalid network map JSON")
)

// The caller caps the request with http.MaxBytesReader. All properties are
// required in v1. encoding/json alone accepts ambiguous duplicate keys,
// case-insensitive names and null in place of a scalar.
func decodePayload(r io.Reader, dst *payload) error {
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	tokens := json.NewTokenizer(data)
	defer tokens.Reset(nil)
	if !utf8.Valid(data) || !tokens.Next() || !matchesSchema(tokens, reflect.TypeFor[payload]()) {
		return errShape
	}
	return json.Unmarshal(data, dst)
}

// Only descend into a container if present in the fixed, non-recursive
// schema. This bounds nesting before unmarshalling the request.
func matchesSchema(t *json.Tokenizer, typ reflect.Type) bool {
	switch typ.Kind() {
	case reflect.Struct, reflect.Map:
		if t.Delim != '{' {
			return false
		}
		fields := make(map[string]reflect.Type)
		if typ.Kind() == reflect.Struct {
			for field := range typ.Fields() {
				fields[field.Tag.Get("json")] = field.Type
			}
		}
		for t.Next() && t.Delim != '}' {
			if t.Delim == ',' {
				continue
			}
			if !t.IsKey || t.Kind().Class() != json.String {
				return false
			}
			name := string(t.String())
			child, exists := fields[name]
			if typ.Kind() == reflect.Map && !exists {
				child = typ.Elem()
			}
			if child == nil || !t.Next() || t.Delim != ':' || !t.Next() || !matchesSchema(t, child) {
				return false
			}
			fields[name] = nil // Any further occurrence is a duplicate.
		}
		if typ.Kind() == reflect.Struct {
			for _, missing := range fields {
				if missing != nil {
					return false
				}
			}
		}
		return t.Delim == '}'
	case reflect.Slice:
		if t.Delim != '[' {
			return false
		}
		for t.Next() && t.Delim != ']' {
			if t.Delim != ',' && !matchesSchema(t, typ.Elem()) {
				return false
			}
		}
		return t.Delim == ']'
	default:
		// json.Unmarshal checks the grammar, scalar types and integer ranges.
		return t.Delim == 0 && t.Kind() != json.Null
	}
}

func validText(s string, limit int, multiline bool) bool {
	if utf8.RuneCountInString(s) > limit {
		return false
	}
	for _, ch := range s {
		if unicode.IsControl(ch) && !(multiline && (ch == '\n' || ch == '\r')) {
			return false
		}
	}
	return true
}

func validName(s string, limit int) bool {
	return s != "" && strings.TrimSpace(s) == s && validText(s, limit, false)
}

func validVLAN(id int) bool {
	return id >= 0 && id <= 4094
}

type connector struct {
	key  string
	port string
}

// Validate checks consistency within the document only. A valid Docker ID
// may be stale or temporarily offline. It must belong to the authorized scope.
func (b Body) Validate() error {
	if b.Version != 1 || !validName(b.Name, 100) {
		return errors.New("invalid network map version or name")
	}
	if len(b.EnvironmentIDs) < 1 || len(b.EnvironmentIDs) > 32 || len(b.Devices) > 200 || len(b.Links) > 500 || len(b.Positions) > 1000 {
		return errors.New("invalid number of environments, devices, links or positions")
	}
	environments := make(map[string]bool)
	for _, id := range b.EnvironmentIDs {
		key := strconv.Itoa(int(id))
		if id <= 0 || int64(id) > 1<<53-1 || environments[key] {
			return errors.New("invalid or duplicate environment")
		}
		environments[key] = true
	}

	devices := make(map[string]string)
	ports := make(map[connector]bool)
	for _, d := range b.Devices {
		if !manualID.MatchString(d.ID) || devices[d.ID] != "" || !validName(d.Name, 100) || !validText(d.Note, 500, true) || len(d.Ports) > 64 {
			return errors.New("invalid device or duplicate device ID")
		}
		switch d.Kind {
		case "site", "rack", "switch", "router", "server", "external", "vpn":
			devices[d.ID] = d.Kind
		default:
			return errors.New("unsupported device kind")
		}
		for _, p := range d.Ports {
			end := connector{"device/" + d.ID, p.Name}
			if !validName(p.Name, 32) || !validVLAN(p.VLAN) || ports[end] {
				return errors.New("invalid or duplicate device port")
			}
			ports[end] = true
		}
	}

	// A hierarchy is at most site / rack / device. Link cycles are allowed.
	for _, d := range b.Devices {
		if d.ParentID == "" {
			continue
		}
		parent := devices[d.ParentID]
		if d.Kind == "site" || (parent != "site" && (parent != "rack" || d.Kind == "rack")) {
			return errors.New("invalid device parent")
		}
	}

	validRef := func(key string) bool {
		prefix, ref, _ := strings.Cut(key, "/")
		if prefix == "device" {
			return devices[ref] != ""
		}
		if !environments[prefix] {
			return false
		}
		kind, id, _ := strings.Cut(ref, "/")
		return ref == "host" || ((kind == "container" || kind == "network") && dockerID.MatchString(id))
	}

	links := make(map[string]bool)
	occupied := make(map[connector]bool)
	for _, l := range b.Links {
		if !manualID.MatchString(l.ID) || links[l.ID] || l.From == l.To || !validText(l.Label, 100, false) || !validVLAN(l.VLAN) {
			return errors.New("invalid link or duplicate link ID")
		}
		links[l.ID] = true
		switch l.Kind {
		case "copper", "fiber", "wireless", "logical", "vpn":
		default:
			return errors.New("unsupported link kind")
		}
		for _, end := range []connector{{l.From, l.FromPort}, {l.To, l.ToPort}} {
			if !validRef(end.key) || (end.port != "" && !ports[end]) {
				return errors.New("invalid link endpoint or port")
			}
			if end.port != "" && (l.Kind == "copper" || l.Kind == "fiber") {
				if occupied[end] {
					return errors.New("port already connected to a physical cable")
				}
				occupied[end] = true
			}
		}
	}

	for key, p := range b.Positions {
		if !validRef(key) || p.X < 0 || p.X > 100000 || p.Y < 0 || p.Y > 100000 {
			return errors.New("invalid node position")
		}
	}
	return nil
}
