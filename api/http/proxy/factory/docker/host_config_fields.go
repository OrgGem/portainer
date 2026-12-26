package docker

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"

	"github.com/docker/docker/api/types/container"
)

// Host settings must be nested under HostConfig on create, including for
// older Docker daemons. Build this list once from the SDK's wire names,
// including promoted resource fields. Keep ordinary Config fields valid.
var hostOnlyFields = func() map[string]bool {
	fields := make(map[string]bool)
	add := func(t reflect.Type, host bool) {
		for _, field := range reflect.VisibleFields(t) {
			if !field.IsExported() || field.Anonymous {
				continue
			}
			name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			if name == "-" {
				continue
			}
			if name == "" {
				name = field.Name
			}
			fields[strings.Map(foldMember, name)] = host
		}
	}
	add(reflect.TypeFor[container.HostConfig](), true)
	add(reflect.TypeFor[container.Config](), false)
	return fields
}()

func validateHostConfigPlacement(body []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return errContainerBody
	}
	for key := range fields {
		if hostOnlyFields[strings.Map(foldMember, key)] {
			return errors.New("place Docker host settings inside HostConfig")
		}
	}
	return nil
}
