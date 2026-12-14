package logexport

import (
	_ "embed"
	"encoding/base64"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"

	portainer "github.com/portainer/portainer/api"
	"github.com/segmentio/encoding/json"
)

//go:embed collector_input.vrl
var collectorInput string

//go:embed collector_project.vrl
var collectorProject string

//go:embed collector_loki.vrl
var collectorLoki string

// CollectorRoute is built from a verified Docker inspection and an approved
// rule. Never accept a program, filesystem root or sink from the request.
type CollectorRoute struct {
	JSONFileSegmentBytes int64 // Source diagnostic only, never part of the Vector graph.
	Storage              *CollectorStorage
	Since, Until         int64
	Rule                 Rule
	Meta                 Event
	EnvironmentID        portainer.EndpointID
	StackID              portainer.StackID
	Directory            string
	Elastic              *ElasticTarget
	Loki                 *LokiTarget
	S3                   *S3Target
}

func (r CollectorRoute) program() (string, error) {
	d, m := r.Rule.Definition, r.Meta
	if !containerDirectory.MatchString("container-"+m.ContainerID) || !destinationID.MatchString(r.Rule.ID) || !destinationID.MatchString(d.DestinationID) ||
		r.Rule.EnabledAt <= 0 || r.Rule.EnabledBy <= 0 || d.ValidateFilter() != nil || !slices.Contains([]string{"stdout", "stderr", "both"}, d.Stream) {
		return "", ErrInvalid
	}
	meta := map[string]string{"environment": m.Environment, "container_id": m.ContainerID, "container_name": m.ContainerName}
	svc := m.Service
	if r.StackID != 0 {
		meta["stack"], meta["service"] = m.Stack, svc
	} else {
		svc = "standalone"
	}
	if revision.MatchString(m.Commit) {
		meta["git_commit"] = m.Commit
	}
	params := map[string]any{
		"meta": meta, "stream": d.Stream, "parser": d.Parser, "id": m.ContainerID, "filter": d.Filter,
		"since": max(r.Rule.EnabledAt, r.Since), "env_id": r.EnvironmentID, "stack_id": r.StackID, "stack_name": m.Stack, "service": svc,
	}
	suffix := collectorLoki
	if r.Loki != nil && r.Elastic != nil || r.S3 != nil && (r.Elastic != nil || r.Loki != nil) {
		return "", ErrInvalid
	}
	if r.Loki == nil && r.Elastic == nil {
		if d.Format.Validate() != nil || !slices.Contains([]string{"text", "json", "postgres", "access"}, d.Parser) || len(r.Directory) > 900 {
			return "", ErrInvalid
		}
		for part := range strings.SplitSeq(r.Directory, "/") {
			if !segment.MatchString(part) && !containerDirectory.MatchString(part) && !serviceName.MatchString(part) {
				return "", ErrInvalid
			}
		}
		fields := make([]Field, 0, len(d.Format.Fields))
		for _, f := range d.Format.Fields {
			if f.Enabled {
				fields = append(fields, f)
			}
		}
		params["fields"], params["codec"], params["separator"], params["relative"] = fields, d.Format.Codec, d.Format.Separator, r.Directory
		if d.Format.Codec == "TSV" {
			params["separator"] = "\t"
		}
		suffix = collectorProject
	} else if !slices.Contains([]string{"auto", "json", "postgres"}, d.Parser) {
		return "", ErrInvalid
	} else if r.Elastic != nil {
		if !r.Elastic.valid() || r.Elastic.EnvironmentID != r.EnvironmentID {
			return "", ErrInvalid
		}
		suffix += "\nrecord.\"@timestamp\" = event_time\nrecord.timestamp = event_time\nrecord.portainer_event_id = uuid_v4()\n. = record\n"
	} else if !r.Loki.AgentCompatible() || r.Loki.EnvironmentID != r.EnvironmentID {
		return "", ErrInvalid
	}
	end := ""
	if r.Until != 0 {
		if r.Until <= max(r.Since, r.Rule.EnabledAt) || r.Loki != nil || r.Elastic != nil || r.S3 != nil {
			return "", ErrInvalid
		}
		end = fmt.Sprintf("if to_unix_timestamp!(.timestamp, unit: \"nanoseconds\") >= %d { abort }\n", r.Until)
	}
	data, err := json.Marshal(params)
	if err != nil {
		return "", err
	}
	// Keep even quotes, template markers and regex literals out of VRL source.
	return "if .container_id != \"" + m.ContainerID + "\" { abort }\ncfg = parse_json!(decode_base64!(\"" + base64.StdEncoding.EncodeToString(data) + "\"))\n" + end + strings.Replace(collectorInput, "__ACCESS_PATTERN__", accessPattern, 1) + filterProgram +
		"if .keep != true || .valid != true { abort }\n}\n" + suffix, nil
}

// A server-local token or loopback address is meaningless on another host.
// No Portainer credentials or secret files are distributed to the Agent.
func (t LokiTarget) AgentCompatible() bool {
	u, err := url.Parse(t.Endpoint)
	return err == nil && t.TokenFile == "" && u.Scheme == "https" && trustedBase(t.Endpoint) && !strings.EqualFold(u.Hostname(), "localhost") && !net.ParseIP(u.Hostname()).IsLoopback()
}

func CollectorConfig(routes []CollectorRoute) ([]byte, error) {
	if len(routes) > 32 {
		return nil, ErrLimit
	}
	sources, transforms, sinks := map[string]any{}, map[string]any{}, map[string]any{}
	ids := []string{}
	for _, r := range routes {
		program, err := r.program()
		if err != nil {
			return nil, err
		}
		id := r.Meta.ContainerID
		ids = append(ids, id)
		name := "route_" + r.Rule.ID + "_" + id
		transforms[name] = map[string]any{"type": "remap", "inputs": []string{"docker"}, "source": program, "drop_on_abort": true, "drop_on_error": true}
		ext := strings.ToLower(r.Rule.Definition.Format.Codec)
		var sink map[string]any
		switch {
		case r.Elastic != nil:
			sink = r.Elastic.vectorConfig()
		case r.Loki != nil:
			sink = r.Loki.vectorConfig()
		case r.S3 != nil:
			if r.S3.EnvironmentID != r.EnvironmentID {
				return nil, ErrInvalid
			}
			sink = r.S3.vectorConfig(r.Rule.Definition.DestinationID, ext)
			sink["key_prefix"] = r.S3.Root(r.Rule.Definition.DestinationID) + "continuous/{{ relative }}/%Y/%m/%d/%H/"
		default:
			sink = map[string]any{
				"type": "file", "base_dir": "/exports", "path": "/exports/{{ relative }}/%Y/%m/%d/%H." + ext,
				"idle_timeout_secs": 1, "encoding": map[string]string{"codec": "text"}, "framing": map[string]string{"method": "newline_delimited"},
			}
		}
		if err := r.configureStorage(sink, ext); err != nil {
			return nil, err
		}
		// A distinct sink per activation prevents mixing deliveries across
		// destination changes. All replicas of the same rule share one writer.
		key := fmt.Sprintf("sink_%s_%d", r.Rule.ID, r.Rule.EnabledAt)
		inputs := []string{name}
		if prev, ok := sinks[key].(map[string]any); ok {
			inputs = append(inputs, prev["inputs"].([]string)...)
			slices.Sort(inputs)
		}
		sink["inputs"] = inputs
		sinks[key] = sink
	}
	if len(ids) == 0 {
		// docker_logs without an allowlist would subscribe to the entire host.
		sources["idle"] = map[string]any{"type": "internal_metrics", "scrape_interval_secs": 60}
		sinks["discard"] = map[string]any{"type": "blackhole", "inputs": []string{"idle"}}
	} else {
		slices.Sort(ids)
		sources["docker"] = map[string]any{"type": "docker_logs", "include_containers": slices.Compact(ids)}
	}
	data, err := json.Marshal(map[string]any{"data_dir": "/var/lib/vector", "timezone": "UTC", "sources": sources, "transforms": transforms, "sinks": sinks})
	if len(data) > 2<<20 {
		return nil, ErrLimit
	}
	return data, err
}
