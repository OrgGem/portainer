package docker

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	httprequest "github.com/portainer/portainer/pkg/libhttp/request"
)

// Container configuration is JSON metadata only. Build contexts, archives,
// image uploads and streaming endpoints never go through this reader.
const maxContainerJSON = 8 << 20

var (
	errContainerBody  = errors.New("expected a single JSON object for the container configuration")
	errContainerField = errors.New("duplicate container configuration key (field names ignore case, map keys are case-sensitive)")
	errContainerSize  = errors.New("container configuration exceeds 8 MiB")
)

func containerMutation(path string) (id string, update, ok bool) {
	if path == "/containers/create" {
		return "", false, true
	}
	target, found := strings.CutPrefix(path, "/containers/")
	if !found {
		return "", false, false
	}
	id, update = strings.CutSuffix(target, "/update")
	return id, update, update && id != ""
}

// Validate before any struct or map decoding. Retain a single immutable copy
// for the authorization and policy readers, and forward untouched bytes when
// no rewrite is needed.
type containerJSONBody struct {
	*bytes.Reader
	data []byte
}

func (*containerJSONBody) Close() error { return nil }

func containerDocument(r *http.Request) ([]byte, error) {
	if b, ok := r.Body.(*containerJSONBody); ok && b.Len() == len(b.data) {
		return b.data, nil
	}
	if r.Body == nil {
		return nil, errContainerBody
	}
	defer r.Body.Close()
	if r.ContentLength > maxContainerJSON {
		return nil, errContainerSize
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, maxContainerJSON+1))
	if err != nil {
		return nil, errContainerBody
	}
	if len(data) > maxContainerJSON {
		return nil, errContainerSize
	}
	if !utf8.Valid(data) {
		return nil, errContainerBody
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	first, err := dec.Token()
	if err != nil || first != json.Delim('{') {
		return nil, errContainerBody
	}
	var schema memberSchema
	if _, update, matched := containerMutation(httprequest.TrimDockerVersion(r.URL.Path)); matched {
		schema = createMembers
		if update {
			schema = updateMembers
		}
	}
	if err := validateMembers(dec, '{', 1, schema); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errContainerBody
	}
	r.Body = &containerJSONBody{Reader: bytes.NewReader(data), data: data}
	return data, nil
}

// Use the same Unicode simple-fold equivalence as strings.EqualFold and
// encoding/json. Taking the smallest rune in the cycle handles non-ASCII
// field names as well as escaped member names decoded by Decoder.Token.
func foldMember(r rune) rune {
	for {
		next := unicode.SimpleFold(r)
		if next <= r {
			return next
		}
		r = next
	}
}

// Only Docker's data maps have case-sensitive keys. Describe the paths to
// them in CreateRequest and UpdateConfig. Object fields, including fields
// inside map values, and unknown extensions keep the default folded check.
type memberSchema struct {
	fields map[string]memberSchema
	entry  *memberSchema // map value
	item   *memberSchema // array element
}

var (
	dataKeys             = memberSchema{entry: &memberSchema{}}
	deviceRequestMembers = memberSchema{fields: map[string]memberSchema{"OPTIONS": dataKeys}}
	endpointMembers      = memberSchema{fields: map[string]memberSchema{"DRIVEROPTS": dataKeys}}
	mountMembers         = memberSchema{fields: map[string]memberSchema{
		"VOLUMEOPTIONS": {fields: map[string]memberSchema{
			"LABELS":       dataKeys,
			"DRIVERCONFIG": {fields: map[string]memberSchema{"OPTIONS": dataKeys}},
		}},
	}}
	hostConfigMembers = memberSchema{fields: map[string]memberSchema{
		"ANNOTATIONS":    dataKeys,
		"PORTBINDINGS":   dataKeys,
		"STORAGEOPT":     dataKeys,
		"SYSCTLS":        dataKeys,
		"TMPFS":          dataKeys,
		"DEVICEREQUESTS": {item: &deviceRequestMembers},
		"LOGCONFIG":      {fields: map[string]memberSchema{"CONFIG": dataKeys}},
		"MOUNTS":         {item: &mountMembers},
	}}
	updateMembers = memberSchema{fields: map[string]memberSchema{
		"DEVICEREQUESTS": {item: &deviceRequestMembers},
	}}
	createMembers = memberSchema{fields: map[string]memberSchema{
		"LABELS":       dataKeys,
		"VOLUMES":      dataKeys,
		"EXPOSEDPORTS": dataKeys,
		"HOSTCONFIG":   hostConfigMembers,
		"NETWORKINGCONFIG": {fields: map[string]memberSchema{
			"ENDPOINTSCONFIG": {entry: &endpointMembers},
		}},
	}}
)

func validateMembers(dec *json.Decoder, open json.Delim, depth int, schema memberSchema) error {
	if depth > 128 {
		return errContainerBody
	}
	seen := map[string]struct{}{}
	for dec.More() {
		var next memberSchema
		if open == '{' {
			t, err := dec.Token()
			key, ok := t.(string)
			if err != nil || !ok {
				return errContainerBody
			}
			if schema.entry != nil {
				next = *schema.entry
			} else {
				key = strings.Map(foldMember, key)
				next = schema.fields[key]
			}
			if _, found := seen[key]; found {
				return errContainerField
			}
			seen[key] = struct{}{}
		} else if schema.item != nil {
			next = *schema.item
		}
		t, err := dec.Token()
		if err != nil {
			return errContainerBody
		}
		if child, ok := t.(json.Delim); ok {
			if child != '{' && child != '[' {
				return errContainerBody
			}
			if err := validateMembers(dec, child, depth+1, next); err != nil {
				return err
			}
		}
	}
	end, err := dec.Token()
	if err != nil || (open == '{' && end != json.Delim('}')) || (open == '[' && end != json.Delim(']')) {
		return errContainerBody
	}
	return nil
}

func containerDocumentError(err error) (*http.Response, error) {
	if errors.Is(err, errContainerSize) {
		return textError(http.StatusRequestEntityTooLarge, err.Error())
	}
	return textError(http.StatusBadRequest, err.Error())
}
