package logexport

import (
	"fmt"
	"slices"
	"strings"
)

// ValidateElasticMapping keeps collector-owned routing fields authoritative.
// An empty field list is the original fixed schema for existing search rules.
func (d Definition) ValidateElasticMapping() error {
	f := d.Format
	if len(f.Fields) == 0 {
		if !slices.Contains([]string{"auto", "json", "postgres"}, d.Parser) || (f.Codec != "" && f.Codec != "JSONL") {
			return fmt.Errorf("%w: choose a mapping for this Elasticsearch input", ErrInvalid)
		}
		return nil
	}
	if !slices.Contains([]string{"text", "access", "json", "postgres"}, d.Parser) || f.Codec != "JSONL" || f.Separator != "," {
		return fmt.Errorf("%w: Elasticsearch mappings require an explicit input and JSON Lines format", ErrInvalid)
	}
	if err := f.Validate(); err != nil {
		return err
	}
	for i, field := range f.Fields {
		if !field.Enabled {
			continue
		}
		reserved := strings.HasPrefix(field.Name, "_") || sensitive.MatchString(field.Name)
		switch field.Name {
		case "environment_id", "stack_id", "portainer_event_id":
			reserved = true
		case "service", "container_name", "container_id", "stream":
			reserved = field.Name != field.Source || field.Type != "string"
		}
		if reserved {
			return fmt.Errorf("%w: Elasticsearch field %d uses a reserved or sensitive output name", ErrInvalid, i+1)
		}
	}
	return nil
}
