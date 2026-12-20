package containers

import (
	"testing"

	"github.com/docker/docker/api/types/container"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/datastore"
	"github.com/portainer/portainer/api/stacks/logexport"
	"github.com/stretchr/testify/require"
)

func TestExternalCollectorRecreateGuard(t *testing.T) {
	_, ds := datastore.MustNewTestStore(t, true, false)
	h := Handler{dataStore: ds}
	reg := logexport.CollectorRegistration{ContainerID: "agent-with-vector", External: &logexport.ExternalCollector{Config: logexport.ExternalMount{Type: "bind", Source: "/srv/vector-config"}}}
	require.NoError(t, ds.Connection().UpdateObject(logexport.Bucket, portainer.LogCollectorKey(1), &reg))
	item := container.InspectResponse{ContainerJSONBase: &container.ContainerJSONBase{ID: "agent-with-vector"}}
	require.Equal(t, 403, h.checkInfrastructureAccess(1, item).StatusCode)
	item.ID = "agent-sharing-vector-config"
	item.Mounts = []container.MountPoint{{Source: "/srv/vector-config"}}
	require.Equal(t, 403, h.checkInfrastructureAccess(1, item).StatusCode)
	require.Nil(t, h.checkInfrastructureAccess(2, item))
}
