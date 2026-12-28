package endpoints

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/adaptive"
	"github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/portainer/portainer/pkg/memorypriority"
	"github.com/stretchr/testify/require"
)

func TestResourcePolicyAuthorizationAndValidation(t *testing.T) {
	h := setupTopology(t)
	for _, path := range []string{"", "/rollback"} {
		for _, method := range []string{"GET", "PUT", "POST", "DELETE"} {
			r := httptest.NewRequest(method, "/endpoints/1/resource-policy"+path, nil)
			allowed := path == "" && (method == "GET" || method == "PUT") || path != "" && method == "POST"
			require.Equal(t, allowed, h.Match(r, &mux.RouteMatch{}))
		}
	}
	admin, user := portainer.AdministratorRole, portainer.StandardUserRole
	for _, r := range []*http.Request{topologyRequest("1", "", admin, user, 1), topologyRequest("1", "", user, user, 1), topologyRequest("1", "", admin, admin, 2)} {
		for _, method := range []string{"GET", "PUT", "POST"} {
			r.Method = method
			require.Equal(t, 403, h.resourcePolicy(httptest.NewRecorder(), r).StatusCode)
		}
	}
	for _, raw := range []string{`{}`, `{"revision":0,"policy":{}}`, `{"revision":-1}`, `{"revision":0}{}`, strings.Repeat(" ", 64<<10) + `{}`, `{"revision":1,"policy":{},"releaseId":"a"}`, `{"revision":1,"releaseId":""}`, `{"revision":2,"memoryInventoryToken":"a","releaseId":"a"}`, `{"revision":1,"releaseId":"a","force":true}`} {
		r := topologyRequest("1", "", admin, admin, 1)
		r.Method = "PUT"
		r.Body = io.NopCloser(strings.NewReader(raw))
		require.Equal(t, 400, h.resourcePolicy(httptest.NewRecorder(), r).StatusCode)
	}
}

func TestResourcePolicyPersistsAcrossServerRestart(t *testing.T) {
	h := setupTopology(t)
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("API-Version", "1.48")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/info"):
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"ID":"test-standalone","OSType":"linux","NCPU":4,"MemTotal":8589934592}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer daemon.Close()
	ep, err := h.DataStore.Endpoint().Endpoint(1)
	require.NoError(t, err)
	ep.URL = "tcp://" + strings.TrimPrefix(daemon.URL, "http://")
	require.NoError(t, h.DataStore.Endpoint().UpdateEndpoint(ep.ID, ep))
	h.DockerClientFactory = client.NewClientFactory(nil, nil)
	p := runtimepolicy.DefaultAdaptivePolicy()
	p.Mode = "observe"
	p.Overrides = runtimepolicy.Overrides{BuildCPUPercent: 22}
	p.MemoryProtection = &memorypriority.Policy{Mode: "observe", RecoveryStableSeconds: 60,
		ThresholdsMiB: memorypriority.Thresholds{Standard: 2048, Priority: 1024, LastResort: 512, RecoverAbove: 3072},
		KeepOrder:     []memorypriority.Rule{{Target: memorypriority.Target{Scope: "service", Value: "app/api"}, Tier: "standard", MinRunning: 1}}}
	input, err := json.Marshal(adaptive.Change{Policy: p})
	require.NoError(t, err)
	for i, method := range []string{"PUT", "GET", "PUT", "PUT"} {
		// Load the persisted controller, without starting its background loop.
		h.Adaptive, err = adaptive.New(h.DataStore, h.DockerClientFactory, h.policyMetrics)
		require.NoError(t, err)
		r := topologyRequest("1", "", portainer.AdministratorRole, portainer.AdministratorRole, 1)
		r.Method = method
		r.Body = io.NopCloser(strings.NewReader(string(input)))
		if i == 3 {
			r.Body = io.NopCloser(strings.NewReader(`{"revision":1,"releaseId":"missing"}`))
		}
		w := httptest.NewRecorder()
		he := h.resourcePolicy(w, r.WithContext(context.WithoutCancel(r.Context())))
		if i >= 2 {
			require.NotNil(t, he)
			require.Equal(t, 409, he.StatusCode)
			continue
		}
		require.Nil(t, he)
		var s adaptive.Status
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &s))
		require.Equal(t, int64(1), s.Revision)
		require.Equal(t, "observe", s.Policy.Mode)
		require.Equal(t, p.MemoryProtection, s.Policy.MemoryProtection)
		require.Equal(t, "pending", s.MemoryProtection.Sync)
		require.False(t, s.Supported)
		require.Len(t, s.History, 1)
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		require.Equal(t, p.Overrides, s.Policy.Overrides)
		require.NotNil(t, s.Effective)
		require.Equal(t, 22, s.Effective.Preview.BuildCPUPercent)
		require.Equal(t, s.Effective.Applied, s.Effective.Global)
	}
	// Older clients omit overrides from a full policy PUT. An explicit
	// empty object from a newer client clears all saved host overrides.
	p.Overrides = runtimepolicy.Overrides{}
	for _, clear := range []bool{false, true} {
		rev := int64(1)
		if clear {
			rev++
		}
		body, err := json.Marshal(adaptive.Change{Policy: p, Revision: rev})
		require.NoError(t, err)
		raw := string(body)
		if clear {
			raw = strings.Replace(raw, `"policy":{`, `"policy":{"overrides":{},`, 1)
		}
		r := topologyRequest("1", "", portainer.AdministratorRole, portainer.AdministratorRole, 1)
		r.Method = "PUT"
		r.Body = io.NopCloser(strings.NewReader(raw))
		w := httptest.NewRecorder()
		require.Nil(t, h.resourcePolicy(w, r.WithContext(context.WithoutCancel(r.Context()))))
		var status adaptive.Status
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &status))
		require.Equal(t, rev+1, status.Revision)
		require.Equal(t, clear, status.Policy.Overrides == (runtimepolicy.Overrides{}))
	}
}

// Before any Docker connection or Agent recovery, the persistent incident
// must prevent the first background deployment from starting a held service.
func TestResourcePolicyRestoresQuarantineBeforeJobs(t *testing.T) {
	h := setupTopology(t)
	daemon := t.Name()
	t.Cleanup(func() { runtimepolicy.SetQuarantines(daemon, nil); runtimepolicy.RemoveGate(daemon) })
	p := runtimepolicy.DefaultAdaptivePolicy()
	p.Mode = "observe"
	state := map[string]any{
		daemon: map[string]any{
			"Owner": 1, "Revision": 8, "Policy": p,
			"MemoryState": map[string]any{"Quarantined": map[string]any{"id-1": map[string]any{"id": "id-1", "name": "worker-1", "phase": "uncertain", "Stack": "lab", "Service": "worker"}}},
		},
	}
	require.NoError(t, h.DataStore.Connection().UpdateObject("settings", []byte("docker-resource-policies-v1"), state))
	require.NoError(t, adaptive.PrimeGates(h.DataStore))
	require.True(t, runtimepolicy.IsQuarantined(daemon, "id-1"))
	require.ErrorIs(t, runtimepolicy.CheckQuarantine(daemon, runtimepolicy.Quarantine{Stack: "lab", Service: "worker"}), runtimepolicy.ErrQuarantined)
	require.NoError(t, runtimepolicy.CheckQuarantine(daemon, runtimepolicy.Quarantine{Stack: "lab", Service: "web"}))
}
