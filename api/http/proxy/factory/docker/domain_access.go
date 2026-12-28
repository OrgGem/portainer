package docker

import (
	"context"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
	p "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	dockertypes "github.com/portainer/portainer/api/docker"
	"github.com/portainer/portainer/api/http/proxy/factory/utils"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/pkg/authorization"
	"github.com/portainer/portainer/pkg/libhttp/request"
	"github.com/segmentio/encoding/json"
)

type dockerAccessKey struct{}

// The proxy receives a stripped URL. Resolve access again here rather than
// trusting a cached transport, a UI decision, or client-supplied resource labels.
type dockerAccess struct {
	access     *authorization.StandaloneAccess
	action     string
	scope      *security.WorkloadScope
	collectors []security.ExternalCollectorResources
}

// AllowsContainer applies the proxy's custom role rules to a container which a
// Portainer API reads for the user instead of forwarding the request.
func AllowsContainer(ctx context.Context, store dataservices.DataStore, access *authorization.StandaloneAccess, cli *client.Client, action string, item container.InspectResponse) (bool, error) {
	a, err := (&Transport{dataStore: store}).newDockerAccess(access, action)
	if err != nil {
		return false, err
	}
	return a.verifiedDaemon(ctx, cli) && a.allowsContainer(item), nil
}

func requestAccess(r *http.Request) *dockerAccess {
	a, _ := r.Context().Value(dockerAccessKey{}).(*dockerAccess)
	return a
}

func (t *Transport) newDockerAccess(a *authorization.StandaloneAccess, action string) (*dockerAccess, error) {
	out := &dockerAccess{access: a, action: action}
	if !strings.HasPrefix(action, "containers.") && !strings.HasPrefix(action, "volumes.") && action != "metrics.view" {
		return out, nil
	}
	scope, err := security.NewWorkloadScope(t.dataStore, a)
	if err != nil {
		return nil, err
	}
	out.scope = scope
	for _, ep := range a.Domain.Endpoints {
		resources, err := security.ReadExternalCollectorResources(t.dataStore.Connection(), ep)
		if err != nil {
			return nil, err
		}
		if resources.HasCollector() {
			out.collectors = append(out.collectors, resources)
		}
	}
	return out, nil
}

func (a *dockerAccess) verifiedDaemon(ctx context.Context, cli *client.Client) bool {
	info, err := cli.Info(ctx)
	return err == nil && info.ID != "" && info.ID == a.access.Domain.DaemonID && info.Swarm.NodeID == "" && strings.EqualFold(info.OSType, "linux")
}

func (a *dockerAccess) protectedContainer(id string, mounts []container.MountPoint) bool {
	if id == "" || (len(id) >= 12 && id[:12] == portainerContainerId) {
		return true
	}
	for _, c := range a.collectors {
		if c.ContainerID == id || c.ProtectsContainer(id, mounts) {
			return true
		}
	}
	for _, m := range mounts {
		if m.Destination == "/var/run/docker.sock" || m.Source == "/var/run/docker.sock" || m.Source == "/run/docker.sock" || dockertypes.IsManagedLogCollectorVolume(m.Name) {
			return true
		}
	}
	return false
}

func (a *dockerAccess) protectedVolume(name string, opts map[string]string) bool {
	if !volumeTextName.MatchString(name) || dockertypes.IsManagedLogCollectorVolume(name) {
		return true
	}
	for _, c := range a.collectors {
		if c.ProtectsMount(name) || usesCollectorDevice(opts, c) {
			return true
		}
	}
	return false
}

func (a *dockerAccess) allowsContainer(item container.InspectResponse) bool {
	if item.ContainerJSONBase == nil || item.Config == nil || a.protectedContainer(item.ID, item.Mounts) || dockertypes.IsManagedInfrastructureContainer(item) {
		return false
	}
	if a.action == "containers.exec" {
		if item.HostConfig == nil || item.HostConfig.Privileged || item.HostConfig.PidMode.IsHost() || item.HostConfig.NetworkMode.IsHost() {
			return false
		}
		for _, m := range item.Mounts {
			if m.Type == "bind" && m.RW {
				return false
			}
		}
	}
	target := a.scope.Container(item.ID, item.Config.Labels)
	return a.access.Allows("containers.view", target) && a.access.Allows(a.action, target)
}

func (a *dockerAccess) allowsVolume(name string, options map[string]string) bool {
	target := p.AccessResource{Kind: "volume", ID: name}
	return !a.protectedVolume(name, options) && a.access.Allows("volumes.view", target) && a.access.Allows(a.action, target)
}

// Lists and inspect responses share the exact resource predicate. In particular
// system networks, public RC labels and previously granted ownership cannot
// bypass selected scope. Do not reveal other containers via network membership.
func (a *dockerAccess) allowsObject(kind p.ResourceControlType, obj map[string]any, detail bool) bool {
	switch kind {
	case p.ContainerResourceControl:
		data, err := json.Marshal(obj)
		if err != nil {
			return false
		}
		if detail {
			var item container.InspectResponse
			return json.Unmarshal(data, &item) == nil && a.allowsContainer(item)
		}
		var item container.Summary
		if json.Unmarshal(data, &item) != nil || a.protectedContainer(item.ID, item.Mounts) || dockertypes.IsManagedInfrastructureSummary(item) {
			return false
		}
		return a.access.Allows("containers.view", a.scope.Container(item.ID, item.Labels))
	case p.VolumeResourceControl:
		name, _ := obj["Name"].(string)
		opts := map[string]string{}
		if options, ok := obj["Options"].(map[string]any); ok {
			for k, v := range options {
				opts[k], _ = v.(string)
			}
		}
		delete(obj, "Options")
		delete(obj, "Mountpoint")
		return a.allowsVolume(name, opts)
	case p.NetworkResourceControl:
		id, _ := obj["Id"].(string)
		delete(obj, "Containers")
		delete(obj, "Services")
		return id != "" && a.access.Allows("networks.view", p.AccessResource{Kind: "network", ID: id})
	}
	return false
}

// Resolve aliases before checking operations, and forward the exact immutable
// ID that was checked. Docker accepts names and short IDs on most endpoints.
func pinDockerResource(r *http.Request, kind, ref, id string) {
	path := request.TrimDockerVersion(r.URL.Path)
	r.URL.Path = strings.TrimSuffix(r.URL.Path, path) + "/" + kind + "/" + id + strings.TrimPrefix(path, "/"+kind+"/"+ref)
	r.URL.RawPath = ""
}

func (t *Transport) authorizeDomainResource(r *http.Request, a *dockerAccess, nodeName, id string, kind p.ResourceControlType) (bool, error) {
	cli, err := t.dockerClientFactory.CreateClient(t.endpoint, nodeName, nil)
	if err != nil {
		return false, err
	}
	defer cli.Close()
	if !a.verifiedDaemon(r.Context(), cli) {
		return false, nil
	}
	switch kind {
	case p.ContainerResourceControl:
		item, err := cli.ContainerInspect(r.Context(), id)
		if err != nil || !a.allowsContainer(item) {
			return false, nil
		}
		if a.action == "containers.delete" && r.URL.Query().Has("force") && !a.access.Allows("containers.kill", a.scope.Container(item.ID, item.Config.Labels)) {
			force := strings.ToLower(r.URL.Query().Get("force"))
			if force != "false" && force != "0" {
				return false, nil
			}
		}
		if strings.HasPrefix(request.TrimDockerVersion(r.URL.Path), "/containers/") {
			pinDockerResource(r, "containers", id, item.ID)
		}
		return true, nil
	case p.VolumeResourceControl:
		if !a.allowsVolume(id, nil) {
			return false, nil
		}
		item, err := cli.VolumeInspect(r.Context(), id)
		if err != nil || item.Name != id || !a.allowsVolume(id, item.Options) {
			return false, nil
		}
		// A local driver may expose a bind of a sensitive host directory.
		if a.action != "volumes.view" && (item.Driver != "local" || len(item.Options) > 0) {
			return false, nil
		}
		return true, nil
	case p.NetworkResourceControl:
		target := p.AccessResource{Kind: "network", ID: id}
		return len(id) == 64 && a.access.Allows(a.action, target), nil
	}
	return false, nil
}

func (t *Transport) proxyDomainImage(r *http.Request, path string, a *dockerAccess) (*http.Response, error) {
	if path == "/images/json" && r.Method == http.MethodGet {
		return t.rewriteOperation(r, func(resp *http.Response, _ *operationExecutor) error {
			rows, err := utils.GetResponseAsJSONArray(resp)
			if err != nil {
				return err
			}
			visible := slices.DeleteFunc(rows, func(row any) bool {
				item, _ := row.(map[string]any)
				id, _ := item["Id"].(string)
				return id == "" || !a.access.Allows("images.view", p.AccessResource{Kind: "image", ID: id})
			})
			return utils.RewriteResponse(resp, visible, http.StatusOK)
		})
	}
	cli, err := t.dockerClientFactory.CreateClient(t.endpoint, r.Header.Get(p.PortainerAgentTargetHeader), nil)
	if err != nil {
		return nil, err
	}
	defer cli.Close()
	if !a.verifiedDaemon(r.Context(), cli) {
		return utils.WriteAccessDeniedResponse()
	}
	if path == "/images/create" && r.Method == http.MethodPost && a.action == "images.pull" {
		if err := t.decorateRegistryAuthenticationHeader(r, r.URL.Query().Get("fromImage")); err != nil {
			return nil, err
		}
		return t.executeDockerRequest(r)
	}
	ref := strings.Split(path, "/")[2]
	image, err := cli.ImageInspect(r.Context(), ref)
	if err != nil || image.ID == "" || !a.access.Allows(a.action, p.AccessResource{Kind: "image", ID: image.ID}) {
		return utils.WriteAccessDeniedResponse()
	}
	pinDockerResource(r, "images", ref, image.ID)
	return t.executeDockerRequest(r)
}

type streamBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (s *streamBody) Close() error {
	s.cancel()
	return s.ReadCloser.Close()
}

func watchDockerStream(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	path := request.TrimDockerVersion(r.URL.Path)
	return path == "/events" || path == "/v2/browse/get" || strings.HasPrefix(path, "/containers/") && (strings.HasSuffix(path, "/stats") || strings.HasSuffix(path, "/logs"))
}
