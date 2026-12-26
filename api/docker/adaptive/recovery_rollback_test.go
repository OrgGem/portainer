package adaptive

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker"
	"github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/api/docker/resourcemetrics"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/stretchr/testify/require"
)

// Drive the production SDK through a rejected pre-Stop journal write or a
// create failure followed by the original repeatedly restarting.
func (e *holdingEngine) recreate(t *testing.T, c *Controller, ep *portainer.Endpoint, reject bool) {
	t.Helper()
	job := &e.items[len(e.items)-1]
	mutations, starts := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			mutations++
		}
		switch path := strings.TrimPrefix(r.URL.Path, "/v1.51"); path {
		case "/_ping":
			w.Header().Set("Api-Version", "1.51")
			return
		case "/info":
			reply(e.info)
			return
		case "/containers/json":
			reply(e.items)
			return
		case "/containers/task/json":
			w.WriteHeader(http.StatusNotFound)
			reply(map[string]string{"message": "vacant name"})
			return
		case "/containers/job/json":
			v, _ := e.ContainerInspect(t.Context(), "job")
			reply(v)
			return
		case "/containers/job/stats":
			reply(container.StatsResponse{ID: "job"})
			return
		case "/containers/job/stop":
			job.State = "exited"
		case "/containers/job/rename":
			job.Names[0] = r.URL.Query().Get("name")
		case "/containers/create":
			w.WriteHeader(http.StatusBadRequest)
			reply(map[string]string{"message": "rejected create"})
			return
		case "/containers/job/start":
			starts++
			job.State = "restarting"
			e.started = time.Now().UTC().Format(time.RFC3339Nano)
		default:
			t.Errorf("unexpected Docker request %s %s", r.Method, path)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	ep.URL = "tcp://" + strings.TrimPrefix(srv.URL, "http://")
	svc := docker.NewContainerService(client.NewClientFactory(nil, nil), nil)
	svc.CPURecovery = c
	_, err := svc.Recreate(t.Context(), ep, "job", false, "", "")
	srv.Close()
	if job.State == "restarting" && starts == 0 {
		require.ErrorContains(t, err, "before Stop")
		require.Zero(t, mutations)
		return
	}
	if reject {
		require.ErrorContains(t, err, "cannot persist")
		require.Zero(t, mutations)
		return
	}
	require.ErrorContains(t, err, "create container error")
	require.ErrorContains(t, err, "recovery pending")
	require.Equal(t, 1, starts)
	require.Equal(t, "/task", job.Names[0])
}

func TestRecreateIsolatesOnlyProvenWorkloads(t *testing.T) {
	for _, mode := range []string{"static", "hybrid"} {
		for _, tc := range []string{"reject before stop", "bounded restart", "low headroom", "unlabelled restart", "already restarting"} {
			t.Run(mode+"/"+tc, func(t *testing.T) {
				c, base, ep, p := fixture(t)
				e := &holdingEngine{base, time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)}
				c.open = func(*portainer.Endpoint) (engine, error) { return e, nil }
				low := tc == "low headroom"
				adopt := tc != "bounded restart" && !low
				reject := tc == "reject before stop"
				if adopt {
					p.Rules = append(p.Rules, runtimepolicy.Rule{Scope: "container", Target: "task", Priority: "normal", Adopt: true})
				}
				var disk []byte
				c.save = func(_ string, s saved) error {
					if reject && len(s.Recoveries) > 0 {
						return errors.New("simulated failure before Stop")
					}
					var err error
					disk, err = json.Marshal(s)
					return err
				}
				h := activate(t, c, base, ep, p)
				measure(t, c, base, h, p.Samples)
				e.usage.CPU.Used = resourcemetrics.Number(.1)
				if mode == "static" {
					p.Mode = mode
					_, err := c.Request(t.Context(), ep, &Change{Revision: h.Revision, Policy: p}, false)
					require.NoError(t, err)
				}
				addManagedJob(base)
				job := &e.items[len(e.items)-1]
				job.Names[0] = "/task"
				if adopt {
					delete(job.Labels, runtimepolicy.Label)
				}
				measure(t, c, base, h, 1)
				assertUnrelatedAdmission(t, base, false)
				require.EqualValues(t, 450000000, e.resources["worker"].NanoCPUs)
				writes := len(e.writes)
				if tc == "already restarting" {
					job.State = "restarting"
				}
				e.recreate(t, c, ep, reject)
				if reject || tc == "already restarting" {
					require.Empty(t, h.Recoveries)
					require.Empty(t, runtimepolicy.RecoveryRecords(e.info.ID))
					job.State = "exited"
					measure(t, c, base, h, 3)
					assertUnrelatedAdmission(t, base, false)
					return
				}
				if low {
					// A healthy reading leaves only 256 MiB above the reserve,
					// less than the additional 512 MiB held for the restart.
					h.sample.AvailableMiB = max(int64(p.MinAvailableMiB), toMiB(part(e.info.MemTotal, p.ReserveMemory))) + 256
				}
				require.True(t, h.healthyForRecovery())
				s, err := c.Request(t.Context(), ep, &Change{Revision: h.Revision}, true)
				require.NoError(t, err)
				require.Equal(t, "observe", s.Policy.Mode)
				require.Equal(t, adopt || low, s.RollbackPending)
				require.Len(t, s.Recoveries, 1)
				var persisted saved
				require.NoError(t, json.Unmarshal(disk, &persisted))
				require.Equal(t, adopt || low, persisted.RollbackPending)
				if adopt || low {
					if adopt {
						require.Len(t, e.writes, writes)
					} else {
						// Restoring CPU shares is independent of raising the hard limit.
						require.EqualValues(t, 512, h.heldMiB)
						require.NotContains(t, e.writes[writes:], "job")
					}
					require.EqualValues(t, 450000000, e.resources["worker"].NanoCPUs)
				} else {
					require.Equal(t, []string{"worker"}, e.writes[writes:])
					require.EqualValues(t, 500000000, e.resources["worker"].NanoCPUs)
					require.EqualValues(t, 512, h.heldMiB)
				}
			})
		}
	}
}
