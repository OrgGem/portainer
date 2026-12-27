package adaptive

import (
	"context"
	"testing"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/resourcemetrics"
	"github.com/stretchr/testify/require"
)

type recoveryNetworkEngine struct {
	cleanupEngine
	reads, changeAt int
}

func (e *recoveryNetworkEngine) ContainerInspect(ctx context.Context, id string) (container.InspectResponse, error) {
	item, err := e.cleanupEngine.ContainerInspect(ctx, id)
	if err == nil && id == "new" {
		e.reads++
		netID := "abc"
		if e.reads == e.changeAt {
			netID = "changed"
		}
		item.NetworkSettings = &container.NetworkSettings{Networks: map[string]*network.EndpointSettings{"web": {NetworkID: netID}}}
	}
	return item, err
}

func TestRecoveryNetworkHandoff(t *testing.T) {
	for _, tc := range []struct {
		name     string
		removed  bool
		changeAt int
	}{
		{"predecessor present, first inspect", false, 1},
		{"predecessor present, second inspect", false, 2},
		{"predecessor gone, first inspect", true, 1},
		{"predecessor gone, second inspect", true, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, e, ep, p := fixture(t)
			addManagedJob(e)
			h := activate(t, c, e, ep, p)
			e.usage.CPU.Used = resourcemetrics.Number(.1)
			measure(t, c, e, h, p.Samples)
			simulateRecreate(t, e, h, "handoff")
			r := h.Recoveries["job"]
			r.OriginalNetworks = `{"web":"abc"}`
			h.Recoveries["job"] = r
			if tc.removed {
				e.items = append(e.items[:len(e.items)-2], e.items[len(e.items)-1])
			}
			cli := &recoveryNetworkEngine{cleanupEngine: cleanupEngine{e}, changeAt: tc.changeAt}
			c.open = func(*portainer.Endpoint) (engine, error) { return cli, nil }
			attempts := 0
			c.handoff = func(portainer.EndpointID, string, string) error {
				attempts++
				return nil
			}
			c.tick(t.Context(), e.info.ID, h)
			require.Zero(t, attempts)
			require.True(t, h.Recoveries["job"].HandoffPending)
			assertUnrelatedAdmission(t, e, true)
			c.tick(t.Context(), e.info.ID, h)
			require.Equal(t, 1, attempts)
			if tc.removed {
				require.Empty(t, h.Recoveries)
			} else {
				require.True(t, h.Recoveries["job"].CleanupPending)
			}
		})
	}
}
