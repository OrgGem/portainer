package adaptive

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/system"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/resourcemetrics"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/stretchr/testify/require"
)

// The existing handoff test covers a deployment with a reservation. In
// Observe Only the same operation can also have no known size or limits.
func TestActivationWaitsForUnmeteredRecreate(t *testing.T) {
	for _, mode := range []string{"hybrid", "static"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, e, ep, p := fixture(t)
				id := t.TempDir()
				e.info.ID = id
				defer runtimepolicy.RemoveGate(id)
				ctx := t.Context()
				if mode == "hybrid" {
					ep.Type = portainer.AgentOnDockerEnvironment
				}
				status, err := c.Request(ctx, ep, &Change{Policy: p}, false)
				require.NoError(t, err)
				obj, _ := c.hosts.Load(id)
				h := obj.(*host)
				e.resources["worker"] = container.Resources{NanoCPUs: 500000000, Memory: 768 << 20, MemorySwap: 768 << 20}
				e.items[0].Labels[runtimepolicy.Label] = "500000000:805306368:0"
				e.usage.CPU.Used = resourcemetrics.Number(.1)
				e.usage.Memory.Used = resourcemetrics.Number((8 << 30) - (1682 << 20))
				c.tick(ctx, id, h)
				var disabled portainer.RuntimeResourcePolicy
				up, err := runtimepolicy.BeginReplacement(ctx, e, disabled)
				require.NoError(t, err)
				require.True(t, up.TrackingOnly())
				defer up.Close()
				require.NoError(t, up.ReserveDeployment())
				create, err := runtimepolicy.BeginCreate(ctx, e, disabled)
				require.NoError(t, err)
				require.True(t, create.TrackingOnly())
				defer create.Close()
				require.Empty(t, e.writes)
				e.items[0].State = "exited"
				e.usage.Memory.Used = resourcemetrics.Number((8 << 30) - (2450 << 20))
				p.Mode = mode
				_, err = c.Request(ctx, ep, &Change{Revision: status.Revision, Policy: p}, false)
				require.NoError(t, err)
				blocked := func() {
					t.Helper()
					c.tick(ctx, id, h)
					require.Contains(t, h.message, "Observe Only")
					a, err := runtimepolicy.Begin(ctx, e, disabled)
					if a != nil {
						a.Close()
					}
					require.ErrorContains(t, err, "unavailable")
					require.Empty(t, e.writes)
				}
				time.Sleep(31 * time.Second)
				blocked()
				create.Commit()
				create.Close()
				create.Close()
				time.Sleep(31 * time.Second)
				blocked()
				read := c.read
				stale, err := read(ctx, ep, e.info)
				require.NoError(t, err)
				time.Sleep(time.Second)
				up.Close() // Stop failed or old worker restarted.
				c.read = func(context.Context, *portainer.Endpoint, system.Info) (resourcemetrics.Usage, error) {
					return stale, nil
				}
				blocked()
				c.read = read
				time.Sleep(31 * time.Second)
				e.items[0].State = "running"
				e.usage.Memory.Used = resourcemetrics.Number((8 << 30) - (1682 << 20))
				c.tick(ctx, id, h)
				a, err := runtimepolicy.Begin(ctx, e, disabled)
				require.NoError(t, err)
				defer a.Close()
				require.ErrorContains(t, a.Apply(&container.HostConfig{Resources: container.Resources{Memory: 800 << 20}}, map[string]string{}, 1), "minimum available")
				require.NoError(t, a.Apply(&container.HostConfig{Resources: container.Resources{Memory: 32 << 20}}, map[string]string{}, 1))
				require.Empty(t, e.writes)
			})
		})
	}
}
