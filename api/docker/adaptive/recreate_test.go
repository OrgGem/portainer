package adaptive

import (
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/stretchr/testify/require"
)

func TestRecreateNeedsVerifiedTemporaryCPU(t *testing.T) {
	c, e, ep, p := fixture(t)
	h := activate(t, c, e, ep, p)
	measure(t, c, e, h, p.Samples)
	id := "worker"
	current := &container.HostConfig{Resources: e.resources[id]}
	require.EqualValues(t, 450000000, current.NanoCPUs)
	_, err := c.RecreateCPU(e.info.ID, id, current)
	require.ErrorContains(t, err, "healthy")
	h.sample = Sample{At: time.Now(), Pressure: "normal"}
	baseline, err := c.RecreateCPU(e.info.ID, id, current)
	require.NoError(t, err)
	require.EqualValues(t, 500000000, baseline)
	manual := *current
	manual.NanoCPUs = 350000000
	baseline, err = c.RecreateCPU(e.info.ID, id, &manual)
	require.NoError(t, err)
	require.Zero(t, baseline, "manual limits take precedence")
	cp := h.Changes[id]
	cp.Pending = &cp.Original
	h.Changes[id] = cp
	_, err = c.RecreateCPU(e.info.ID, id, current)
	require.ErrorContains(t, err, "confirm")
}
