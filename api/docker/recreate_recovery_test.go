package docker_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/system"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/datastore"
	"github.com/portainer/portainer/api/docker"
	"github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/stretchr/testify/require"
)

// Mirror Docker's Inspect response between Create and Start. Faults
// injected after Start must not fire during the pre-Start resource check.
type createdReplacement struct {
	HostConfig *container.HostConfig
	Labels     map[string]string
}

func (p createdReplacement) inspect(name string, running bool) container.InspectResponse {
	state := &container.State{Status: "created"}
	if running {
		state.Running, state.Status = true, "running"
	}
	return container.InspectResponse{
		ContainerJSONBase: &container.ContainerJSONBase{ID: "new", Name: name, State: state, HostConfig: p.HostConfig},
		Config:            &container.Config{Image: "alpine:3.20", Labels: p.Labels}, NetworkSettings: &container.NetworkSettings{},
	}
}

// Exercise the real Docker SDK and rollback path with a lost response at
// each handoff. No case may start a second copy or remove a running one.
func TestRecreateReconcilesPartialOperations(t *testing.T) {
	const (
		pending  = "pending"
		restored = "restored"
		replaced = "replaced"
		handoff  = "handoff"
	)
	for _, tc := range []struct {
		step        string
		outcome     string
		wantCleanup bool
		slowRename  bool
	}{
		{step: "stop timeout", outcome: restored},
		{step: "rename timeout", outcome: restored},
		{step: "create failed", outcome: restored},
		{step: "create timeout name occupied", outcome: pending},
		{step: "failed to restore name", outcome: pending},
		{step: "start timeout accepted", outcome: replaced},
		{step: "start timeout unverified", outcome: pending},
		{step: "start timeout wrong ID", outcome: pending},
		{step: "start rejected", outcome: restored},
		{step: "start rejected and slow rename", outcome: restored, slowRename: true},
		{step: "start rejected and cleanup failed", outcome: pending},
		{step: "start rejected and cleanup timeout", outcome: restored},
		{step: "both IDs running after timeout", outcome: pending},
		{step: "old removal failed stopped", outcome: replaced, wantCleanup: true},
		{step: "old removal failed stopped while replacement restarts", outcome: replaced, wantCleanup: true},
		{step: "old removal failed running", outcome: pending},
		{step: "old restart timeout accepted", outcome: restored},
		{step: "policy changed before Start", outcome: restored},
		{step: "CPU changed before Start", outcome: restored},
		{step: "RAM changed before Start", outcome: restored},
		{step: "final inspection failed", outcome: handoff},
		{step: "old removal failed then final inspection failed", outcome: handoff, wantCleanup: true},
		{step: "old removal failed then final inspection different ID", outcome: pending},
		{step: "old removal failed then final inspection missing", outcome: pending},
		{step: "final inspection different ID", outcome: pending},
		{step: "final inspection missing", outcome: pending},
	} {
		t.Run(tc.step, func(t *testing.T) {
			_, store := datastore.MustNewTestStore(t, true, false)
			p := runtimepolicy.DefaultAdaptivePolicy()
			p.Mode = "hybrid"
			p.Rules = []runtimepolicy.Rule{{Scope: "container", Target: "job-0", Priority: "normal", Adopt: true, MaxCPUPercent: 5}}
			daemon := t.Name()
			runtimepolicy.SetHostGate(daemon, p, time.Now(), "normal", 9000, map[string]runtimepolicy.Adopted{"old": {CPU: 3000000000, Memory: 1000 << 20, MaxCPU: 200000000, MaxMemory: 1000 << 20}}, false)
			defer runtimepolicy.RemoveGate(daemon)
			var mu sync.Mutex
			name := "/job-0"
			oldRunning, newRunning := true, false
			var oldStarts, newStarts, restoreAttempts int
			var created createdReplacement
			removed := false
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				fail := func(status int) {
					w.WriteHeader(status)
					_ = json.NewEncoder(w).Encode(map[string]string{"message": "Docker operation failed"})
				}
				inspect := func(id, name string, running bool) {
					_ = json.NewEncoder(w).Encode(container.InspectResponse{
						ContainerJSONBase: &container.ContainerJSONBase{ID: id, Name: name, State: &container.State{Running: running}, HostConfig: &container.HostConfig{Resources: container.Resources{NanoCPUs: 3000000000, Memory: 1000 << 20}}},
						Config:            &container.Config{Image: "alpine:3.20", Labels: map[string]string{}}, NetworkSettings: &container.NetworkSettings{},
					})
				}
				switch path := strings.TrimPrefix(r.URL.Path, "/v1.51"); path {
				case "/_ping":
					w.Header().Set("Api-Version", "1.51")
					return
				case "/info":
					_ = json.NewEncoder(w).Encode(system.Info{ID: daemon, NCPU: 4, MemTotal: 10000 << 20, OSType: "linux", CPUCfsQuota: true, CPUCfsPeriod: true, MemoryLimit: true})
					return
				case "/containers/json":
					_ = json.NewEncoder(w).Encode([]container.Summary{{ID: "old", Names: []string{name}, State: "running"}})
					return
				case "/containers/old/json":
					if tc.slowRename && restoreAttempts == 5 && !oldRunning {
						// Rename completed within 8s. Confirmation can arrive
						// after that window without issuing a sixth attempt.
						time.Sleep(1200 * time.Millisecond)
					}
					inspect("old", name, oldRunning)
					return
				case "/containers/new/json":
					if newStarts == 0 && !removed {
						_ = json.NewEncoder(w).Encode(created.inspect("/job-0", false))
						return
					}
					switch {
					case removed || strings.HasSuffix(tc.step, "final inspection missing"):
						fail(404)
					case strings.HasSuffix(tc.step, "final inspection failed"):
						fail(503)
					case strings.HasSuffix(tc.step, "final inspection different ID"):
						inspect("another", "/job-0", true)
					case tc.step == "start timeout unverified":
						fail(503)
					case tc.step == "start timeout wrong ID":
						inspect("another", "/job-0", false)
					case tc.step == "old removal failed stopped while replacement restarts":
						_ = json.NewEncoder(w).Encode(container.InspectResponse{
							ContainerJSONBase: &container.ContainerJSONBase{ID: "new", Name: "/job-0", State: &container.State{Running: true, Restarting: true}},
							Config:            &container.Config{},
						})
					default:
						inspect("new", "/job-0", newRunning)
					}
					return
				case "/containers/job-0/json":
					if tc.step == "create timeout name occupied" {
						inspect("other", "/job-0", true)
					} else {
						fail(404)
					}
					return
				case "/containers/old/stop":
					oldRunning = false
					if tc.step == "stop timeout" {
						fail(504)
						return
					}
				case "/containers/old/rename":
					if tc.slowRename && name == "/job-0-old" {
						// The replacement ID is known and has already been removed.
						// Four slow calls leave time for a fifth attempt only
						// if their duration counts towards the retry delay.
						restoreAttempts++
						if restoreAttempts < 5 {
							time.Sleep(1550 * time.Millisecond)
							fail(500)
							return
						}
					}
					if tc.step == "failed to restore name" && name == "/job-0-old" {
						fail(409)
						return
					}
					name = r.URL.Query().Get("name")
					if tc.step == "rename timeout" && name == "/job-0-old" {
						fail(504)
						return
					}
				case "/containers/create":
					switch tc.step {
					case "create failed", "failed to restore name", "old restart timeout accepted":
						fail(500)
						return
					case "create timeout name occupied":
						fail(504)
						return
					case "policy changed before Start":
						changed := p
						changed.Mode = "static"
						runtimepolicy.SetGate(daemon, changed, time.Now(), "normal", 9000)
					}
					if err := json.NewDecoder(r.Body).Decode(&created); err != nil || created.HostConfig == nil {
						t.Error("invalid Create request")
						fail(400)
						return
					}
					switch tc.step {
					case "CPU changed before Start":
						created.HostConfig.NanoCPUs += 100000000
					case "RAM changed before Start":
						created.HostConfig.Memory = 0
					}
					w.WriteHeader(201)
					_ = json.NewEncoder(w).Encode(container.CreateResponse{ID: "new"})
					return
				case "/containers/new/start":
					newStarts++
					if oldRunning {
						t.Error("starting replacement with original running")
					}
					if tc.slowRename || strings.HasPrefix(tc.step, "start rejected") {
						fail(500)
						return
					}
					newRunning = true
					if strings.HasPrefix(tc.step, "old removal failed") || strings.HasPrefix(tc.step, "final inspection") {
						break
					}
					oldRunning = tc.step == "both IDs running after timeout"
					fail(504)
					return
				case "/containers/new":
					if r.Method != http.MethodDelete || r.URL.Query().Get("force") == "1" || newRunning {
						t.Error("unsafe cleanup of replacement")
					}
					if tc.step == "start rejected and cleanup failed" {
						fail(500)
						return
					}
					removed = true
					if tc.step == "start rejected and cleanup timeout" {
						fail(504)
						return
					}
				case "/containers/old":
					if r.Method != http.MethodDelete || oldRunning || !newRunning {
						t.Error("unsafe removal of original")
					}
					if strings.HasPrefix(tc.step, "old removal failed") {
						oldRunning = tc.step == "old removal failed running"
						fail(409)
						return
					}
				case "/containers/old/start":
					oldStarts++
					if newRunning || oldRunning || name != "/job-0" {
						t.Error("unsafe restart of original")
					}
					oldRunning = true
					if tc.step == "old restart timeout accepted" {
						fail(504)
						return
					}
				default:
					t.Errorf("unexpected operation %s %s", r.Method, path)
					fail(500)
					return
				}
				w.WriteHeader(204)
			}))
			svc := docker.NewContainerService(client.NewClientFactory(nil, nil), store)
			ep := &portainer.Endpoint{Type: portainer.DockerEnvironment, URL: "tcp://" + strings.TrimPrefix(srv.URL, "http://")}
			item, err := svc.Recreate(t.Context(), ep, "old", false, "", "")
			srv.Close()
			if tc.outcome == pending || tc.wantCleanup {
				record, ok := runtimepolicy.RecoveryRecords(daemon)["old"]
				require.True(t, ok)
				require.Equal(t, "job-0", record.Name)
				require.NotEmpty(t, record.Reason)
				if newStarts > 0 {
					require.Equal(t, "new", record.ReplacementID)
				}
				require.Equal(t, tc.wantCleanup, record.CleanupPending)
				if tc.wantCleanup {
					require.False(t, record.HandoffPending)
				}
			}
			var confirmed *docker.RecreateHandoffError
			require.Equal(t, tc.outcome == handoff, errors.As(err, &confirmed))
			switch tc.outcome {
			case handoff:
				require.Nil(t, item)
				require.Equal(t, "new", confirmed.ReplacementID)
				require.NotNil(t, errors.Unwrap(confirmed))
				require.True(t, newRunning)
				require.False(t, oldRunning)
				require.Zero(t, oldStarts)
			case replaced:
				require.NoError(t, err)
				require.Equal(t, "new", item.ID)
				require.Zero(t, oldStarts)
				require.True(t, newRunning)
			case restored:
				require.Error(t, err)
				require.NotContains(t, err.Error(), "recovery pending")
				require.Equal(t, 1, oldStarts)
				if tc.slowRename {
					require.Equal(t, 5, restoreAttempts)
					require.True(t, removed)
				}
				if tc.step == "CPU changed before Start" || tc.step == "RAM changed before Start" {
					require.ErrorContains(t, err, "resource limits before Start")
					require.Zero(t, newStarts)
					require.True(t, removed)
				}
				if tc.step == "policy changed before Start" {
					require.ErrorContains(t, err, "policy changed")
					require.Zero(t, newStarts)
					require.True(t, removed)
				}
			case pending:
				require.ErrorContains(t, err, "recovery pending")
				require.Zero(t, oldStarts)
			}
		})
	}
}
