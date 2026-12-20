package logexport

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
)

// TopologyTargets references the operator's startup catalogs. Only the result
// of checking an existing binding appears in the response.
type TopologyTargets struct {
	S3            []S3Target
	Loki          map[portainer.EndpointID]LokiTarget
	Elasticsearch map[portainer.EndpointID]ElasticTarget
}

// Topology describes the saved rules and the last recorded collector sync.
// It deliberately makes no claims about current delivery or replica health.
type Topology struct {
	Managed                          bool
	ContainerID, SyncState           string
	AppliedRevision, DesiredRevision uint64
	LastVerified                     int64
	Rules                            []TopologyRule
}

type TopologyRule struct {
	ID, SourceID, Service, DestinationID, Kind, Status string
	Enabled                                            bool
	ContainerIDs                                       []string `json:",omitempty"`
	// nil means there is no usable acknowledgement. An empty set is a
	// confirmed revision without any routes for this exact rule generation.
	AppliedContainers []string
}

var topologySource = regexp.MustCompile(`^(stack/[1-9][0-9]*/[0-9]+|container/[a-f0-9]{64})$`)

// ReadTopology reads rules and acknowledgement in one transaction, so a
// concurrent rule change cannot be paired with the wrong collector revision.
func (targets TopologyTargets) ReadTopology(db portainer.Connection, ep *portainer.Endpoint) (Topology, error) {
	var config Config
	var reg CollectorRegistration
	err := db.ViewTx(func(tx portainer.Transaction) error {
		var err error
		config, err = read(tx, []byte(strconv.Itoa(int(ep.ID))))
		if err != nil {
			return err
		}
		err = tx.GetObject(Bucket, portainer.LogCollectorKey(ep.ID), &reg)
		if dataservices.IsErrObjectNotFound(err) {
			return nil
		}
		return err
	})
	if err != nil {
		return Topology{}, err
	}

	v := Topology{
		Managed:         ep.Type == portainer.AgentOnDockerEnvironment || reg.ContainerID != "",
		AppliedRevision: reg.AppliedRevision, DesiredRevision: reg.DesiredRevision,
		LastVerified: reg.LastVerified, Rules: []TopologyRule{},
	}
	if containerDirectory.MatchString("container-" + reg.ContainerID) {
		v.ContainerID = reg.ContainerID
	}
	switch reg.SyncState {
	case "Synced", "Pending", "Applying", "Verifying", "Failed", "Paused", "Pausing", "Rollback pending", "Rolling back", "Rolled back":
		v.SyncState = reg.SyncState
	default:
		v.SyncState = "Unverified"
	}

	// Resolve only opaque destination IDs and approved bindings. Never fall
	// back to a name when a destination was deleted or reconfigured.
	destinations := make(map[string]string)
	linked := make(map[string]bool)
	for _, d := range config.Destinations {
		if !destinationID.MatchString(d.ID) {
			continue
		}
		switch d.Kind {
		case "Host":
			linked[d.ID] = true
		case "S3":
			_, linked[d.ID] = config.S3Target(targets.S3, ep.ID, d.ID)
		case "Loki":
			t, ok := targets.Loki[ep.ID]
			linked[d.ID] = ok && reg.LocalExportRoot == "" && (!v.Managed || t.AgentCompatible()) && t.Fingerprint() == config.SearchBindings[d.ID]
		case ElasticKind:
			t, ok := reg.ElasticsearchTarget(ep.ID, targets.Elasticsearch)
			linked[d.ID] = ok && reg.LocalExportRoot == "" && v.Managed && t.Fingerprint() == config.SearchBindings[d.ID]
		default:
			continue
		}
		destinations[d.ID] = d.Kind
	}
	for _, rule := range config.Rules {
		d := rule.Definition
		kind, ok := destinations[d.DestinationID]
		if !ok || !destinationID.MatchString(rule.ID) || !topologySource.MatchString(rule.SourceID) || (d.Service != "" && !serviceName.MatchString(d.Service)) {
			continue
		}
		row := TopologyRule{
			ID: rule.ID, SourceID: rule.SourceID, Service: d.Service,
			DestinationID: d.DestinationID, Kind: kind, Enabled: rule.EnabledBy != 0, ContainerIDs: d.ContainerIDs,
		}
		switch {
		case slices.Contains(reg.StoppingRules, rule.ID):
			row.Status = "Pending stop"
		case !linked[d.DestinationID]:
			row.Status = "Unlinked"
		case row.Enabled:
			row.Status = "Enabled"
		case kind == "Loki" || kind == ElasticKind:
			row.Status = "Stopped"
		default:
			row.Status = "Draft"
		}
		if row.Enabled && reg.HotReload && reg.AppliedRevision != 0 && !reg.Paused && !reg.QuotaSuspended && rule.EnabledAt > 0 {
			row.AppliedContainers = []string{}
			prefix := rule.ID + "/" + strconv.FormatInt(rule.EnabledAt, 10) + "/"
			for _, key := range reg.ActiveRoutes {
				id, found := strings.CutPrefix(key, prefix)
				if found && containerDirectory.MatchString("container-"+id) {
					row.AppliedContainers = append(row.AppliedContainers, id)
				}
			}
		}
		v.Rules = append(v.Rules, row)
	}
	return v, nil
}
