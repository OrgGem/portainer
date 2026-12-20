package security

import (
	"path"
	"strings"

	"github.com/docker/docker/api/types/container"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/stacks/logexport"
)

// ExternalCollectorResources is the authorization projection of a collector
// registration. Externally created containers have no Portainer-owned name or
// label. Read the live registration once per restricted operation so changes
// take effect without flushing a Docker proxy cache.
type ExternalCollectorResources struct {
	ContainerID string
	External    *logexport.ExternalCollector
}

func ReadExternalCollectorResources(db portainer.ReadTransaction, id portainer.EndpointID) (ExternalCollectorResources, error) {
	var resources ExternalCollectorResources
	err := db.GetObject(portainer.LogExportBucket, portainer.LogCollectorKey(id), &resources)
	if dataservices.IsErrObjectNotFound(err) {
		return ExternalCollectorResources{}, nil
	}
	return resources, err
}

// HasCollector reports whether any managed or external Vector collector is
// currently registered for this environment.
func (r ExternalCollectorResources) HasCollector() bool {
	return r.ContainerID != "" || r.External != nil
}

func pathOverlaps(candidate, protected string) bool {
	p := path.Clean(candidate)
	target := path.Clean(protected)
	return p == "/" || p == target || strings.HasPrefix(p, target+"/") || strings.HasPrefix(target, p+"/")
}

// Protect both shared volumes and overlapping host directories. A bind of a
// parent directory also includes its private config, data or archive subtree.
func (r ExternalCollectorResources) ProtectsMount(source string) bool {
	if r.External == nil || source == "" {
		return false
	}
	for _, m := range []logexport.ExternalMount{r.External.Config, r.External.Data, r.External.Exports} {
		if m.Type == "volume" && m.Source == source {
			return true
		}
		if m.Type == "bind" && path.IsAbs(source) && pathOverlaps(source, m.Source) {
			return true
		}
	}
	return false
}

// ProtectsHostPath blocks host paths that expose the Docker daemon socket or
// Docker volume storage (including collector config/keys) while any collector
// is registered on the environment.
func (r ExternalCollectorResources) ProtectsHostPath(source string) bool {
	if !r.HasCollector() || source == "" || !path.IsAbs(source) {
		return false
	}
	for _, sensitive := range []string{"/var/run/docker.sock", "/run/docker.sock", "/var/lib/docker"} {
		if pathOverlaps(source, sensitive) {
			return true
		}
	}
	return false
}

// Include an Agent sharing Vector's private mounts even if the selected
// collector is a separate sidecar.
func (r ExternalCollectorResources) ProtectsContainer(id string, mounts []container.MountPoint) bool {
	if r.External == nil {
		return false
	}
	if id == r.ContainerID {
		return true
	}
	for _, m := range mounts {
		if r.ProtectsMount(m.Name) || r.ProtectsMount(m.Source) {
			return true
		}
	}
	return false
}
