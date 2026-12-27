package adaptive

import (
	"testing"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/resourcemetrics"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/stretchr/testify/require"
)

// A separate Docker operation can change the pair after the sampler narrowed
// the hold. Admission already has a fresh list, so it must not ignore drift.
func TestRecoveryChangesBeforeNextSample(t *testing.T) {
	for _, change := range []string{"old restarted", "new restarting", "renamed", "changed allocation", "removed"} {
		t.Run(change, func(t *testing.T) {
			c, e, ep, p := fixture(t)
			p.CPUWeights, p.MemoryReservation = false, false
			addManagedJob(e)
			h := activate(t, c, e, ep, p)
			e.usage.CPU.Used = resourcemetrics.Number(.1)
			measure(t, c, e, h, p.Samples)
			simulateRecreate(t, e, h, "cleanup")
			c.open = func(*portainer.Endpoint) (engine, error) { return cleanupEngine{e}, nil }
			c.tick(t.Context(), e.info.ID, h)
			assertUnrelatedAdmission(t, e, false)

			i := len(e.items) - 1
			switch change {
			case "old restarted":
				e.items[i-1].State = "running"
			case "new restarting":
				e.items[i].State = "restarting"
			case "renamed":
				e.items[i].Names[0] = "/moved"
			case "changed allocation":
				e.items[i].Labels[runtimepolicy.Label] = "100000000:67108864:0"
			case "removed":
				e.items = append(e.items[:i-1], e.items[i])
			}
			assertUnrelatedAdmission(t, e, true)
			require.Contains(t, h.Recoveries, "job")
			if change == "old restarted" {
				// Returning to the same list state does not prove the two
				// processes or their limits still match the earlier sample.
				e.items[i-1].State = "exited"
				assertUnrelatedAdmission(t, e, true)
				c.tick(t.Context(), e.info.ID, h)
				assertUnrelatedAdmission(t, e, false)
			}
			if change == "removed" {
				c.tick(t.Context(), e.info.ID, h)
				require.Empty(t, h.Recoveries)
				assertUnrelatedAdmission(t, e, false)
			}
		})
	}
}
