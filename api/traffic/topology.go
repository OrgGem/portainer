package traffic

import (
	"errors"
	"strconv"
	"strings"

	portainer "github.com/portainer/portainer/api"
)

// Topology is a confirmed gateway configuration. Historical entries have no
// live container ID. Status describes the saved operation, not runtime health.
type Topology struct {
	Installed   bool
	Status      string
	Revision    int
	Created     int64
	NetworkMode string
	ContainerID string
	Routes      []TopologyRoute
}

// TopologyRoute.ID is the generated HAProxy backend identifier. Host is the
// inbound SNI match for TLS passthrough. HTTPSPort denotes TLS termination.
type TopologyRoute struct {
	ID, Kind, Address string
	Port, HTTPSPort   int
	Host, Path        string
	Maintenance       bool
	Redirect          bool
	AccessLog         bool
	Targets           []TopologyTarget
}

// TopologyTarget identifies either a Compose service in this environment or an
// external host. Weight is a percentage for Compose and a relative server
// weight for proxy targets. TLS means HAProxy initiates upstream TLS.
type TopologyTarget struct {
	StackID             portainer.StackID
	CreationDate        int64
	Service, Address    string
	Port, Weight        int
	Canary, Backup, TLS bool
}

var errInvalidTopology = errors.New("invalid applied gateway configuration")

// ReadTopology deliberately bypasses Execute. Even a status request can
// reconcile a pending change or retire an old pair. Only the endpoint's
// durable snapshot is needed here, with no Docker or gateway calls.
func ReadTopology(db portainer.Connection, id portainer.EndpointID) (Topology, error) {
	state, err := load(db, id)
	if err != nil {
		return Topology{}, err
	}
	return appliedTopology(state)
}

// ReadTopologyHistory projects one consistent read of the gateway state. The
// current revision is authoritative even if an old store omitted it from
// History. History is newest first and normally contains up to 20 entries.
func ReadTopologyHistory(db portainer.Connection, id portainer.EndpointID) ([]Topology, error) {
	state, err := load(db, id)
	if err != nil {
		return nil, err
	}
	if state.Pair.Token == "" || state.Applied.Number < 1 {
		return []Topology{}, nil
	}
	current, err := appliedTopology(state)
	if err != nil {
		return nil, err
	}
	rows := []Topology{current}
	for _, rev := range state.History {
		if len(rows) >= 20 {
			break
		}
		if rev.Number < 1 || rev.Number >= rows[len(rows)-1].Revision {
			continue
		}
		row, err := revisionTopology(Topology{Installed: true, Status: "Historical", Routes: []TopologyRoute{}}, rev, state.Pair.Gateway)
		if err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func appliedTopology(state State) (Topology, error) {
	out := Topology{Status: "Not installed", Routes: []TopologyRoute{}}
	if state.Pair.Token == "" {
		return out, nil
	}
	out.Installed = true
	switch state.Status {
	case "Installing", "Stopped", "Synced", "Applying", "Drift detected", "Rolled back", "Previous revision verified":
		out.Status = state.Status
	default:
		out.Status = "Unknown"
	}
	if proxyIDPattern.MatchString(state.Pair.Proxy) {
		out.ContainerID = state.Pair.Proxy
	}
	return revisionTopology(out, state.Applied, state.Pair.Gateway)
}

func revisionTopology(out Topology, rev Revision, gateway Gateway) (Topology, error) {
	// Revisions created before the listener fields were persisted used the
	// gateway's published binding, not the internal HAProxy container ports.
	if rev.Address == "" {
		rev.Address = gateway.Address
	}
	if rev.Port == 0 {
		rev.Port = gateway.Port
	}
	if rev.NetworkMode == "" {
		rev.NetworkMode = gateway.NetworkMode
	}
	out.Revision, out.Created, out.NetworkMode = rev.Number, rev.Created, rev.EffectiveNetworkMode()
	for _, route := range rev.Routes {
		if route.Disabled {
			continue
		}
		row, err := composeTopology(rev, route)
		if err != nil {
			return Topology{}, err
		}
		out.Routes = append(out.Routes, row)
	}
	for _, proxy := range rev.Proxies {
		if proxy.Disabled {
			continue
		}
		row, err := proxyTopology(rev, proxy)
		if err != nil {
			return Topology{}, err
		}
		out.Routes = append(out.Routes, row)
	}
	return out, nil
}

func composeTopology(rev Revision, route Route) (TopologyRoute, error) {
	row := TopologyRoute{
		ID: backend(route), Kind: "compose", Address: rev.EffectiveAddress(), Port: rev.EffectivePort(),
		Host: route.Host, Path: route.Path, Maintenance: route.Maintenance, Redirect: route.Redirect, AccessLog: route.AccessLog,
	}
	if route.Certificate != "" {
		row.HTTPSPort = rev.HTTPSPort
	}
	primary, ok := composeTarget(route.Source, route.Port, 100-route.CanaryPercent, false)
	if !ok || !isIPLiteral(row.Address) || !domain.MatchString(row.Host) || !pathPattern.MatchString(row.Path) {
		return TopologyRoute{}, errInvalidTopology
	}
	row.Targets = []TopologyTarget{primary}
	if route.Canary != "" {
		canary, ok := composeTarget(route.Canary, route.CanaryPort, route.CanaryPercent, true)
		if !ok || stackPart(route.Canary) != stackPart(route.Source) {
			return TopologyRoute{}, errInvalidTopology
		}
		row.Targets = append(row.Targets, canary)
	}
	return row, nil
}

func composeTarget(source string, port, percent int, canary bool) (TopologyTarget, bool) {
	if !sourcePattern.MatchString(source) || percent < 0 || percent > 100 {
		return TopologyTarget{}, false
	}
	parts := strings.Split(source, "/")
	id, err := strconv.Atoi(parts[0])
	if err != nil || id <= 0 {
		return TopologyTarget{}, false
	}
	created, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return TopologyTarget{}, false
	}
	return TopologyTarget{
		StackID: portainer.StackID(id), CreationDate: created, Service: parts[2],
		Port: port, Weight: percent, Canary: canary,
	}, true
}

func proxyTopology(rev Revision, proxy ProxyRoute) (TopologyRoute, error) {
	row := TopologyRoute{
		ID: proxyBackend(proxy), Kind: proxy.Kind, Address: effectiveListenAddress(proxy, rev),
		Port: proxy.ListenPort, Host: strings.ToLower(proxy.Host), AccessLog: proxy.AccessLog,
		Targets: make([]TopologyTarget, 0, len(proxy.Targets)),
	}
	switch proxy.Kind {
	case ProxyKindHTTPShared, ProxyKindHTTPDedicated:
		row.Path = effectiveProxyPath(proxy)
		if !pathPattern.MatchString(row.Path) {
			return TopologyRoute{}, errInvalidTopology
		}
		if proxy.Kind == ProxyKindHTTPShared {
			row.Address, row.Port, row.Redirect = rev.EffectiveAddress(), rev.EffectivePort(), proxy.Redirect
			if proxy.Certificate != "" {
				row.HTTPSPort = rev.HTTPSPort
			}
		} else if proxy.Certificate != "" {
			row.HTTPSPort, row.Port = proxy.ListenPort, 0
		}
	case ProxyKindTCPDedicated, ProxyKindTLSSNI:
		// These listeners forward bytes without interpreting HTTP paths.
	default:
		return TopologyRoute{}, errInvalidTopology
	}
	if !isIPLiteral(row.Address) || row.Host != "" && !domain.MatchString(row.Host) {
		return TopologyRoute{}, errInvalidTopology
	}
	for _, target := range proxy.Targets {
		address := canonicalTargetAddress(target.Address)
		if !isIPLiteral(address) && !domain.MatchString(address) {
			return TopologyRoute{}, errInvalidTopology
		}
		weight := target.Weight
		if weight <= 0 {
			weight = 100 // same default as renderProxyServerLine
		}
		row.Targets = append(row.Targets, TopologyTarget{
			Address: address, Port: target.Port, Weight: weight, Backup: target.Backup, TLS: target.SSL,
		})
	}
	return row, nil
}
