package endpoints

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/docker/docker/api/types/system"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/api/docker/resourcemetrics"
	"github.com/portainer/portainer/pkg/fips"
	"github.com/portainer/portainer/pkg/testhelpers"
	"github.com/stretchr/testify/require"
)

func TestAgentPolicyMemoryAge(t *testing.T) {
	fips.InitFIPS(false)
	h := Handler{DockerClientFactory: client.NewClientFactory(testhelpers.NewStubSignatureService(), nil)}
	for _, tc := range []struct {
		name                            string
		cacheAge                        time.Duration
		legacy, missingStorage, noClock bool
	}{
		{name: "fresh"},
		{name: "cached", cacheAge: 24 * time.Second},
		{name: "legacy cached", legacy: true, cacheAge: 24 * time.Second},
		{name: "legacy missing storage", missingStorage: true, cacheAge: 24 * time.Second},
		{name: "no comparable clock", noClock: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The Agent clock is ahead of the server. Its cached measurement
			// must retain both its age and its original identity.
			served := time.Now().UTC().Add(2 * time.Hour)
			sample := served.Add(-tc.cacheAge)
			if !tc.legacy && !tc.missingStorage {
				sample = sample.Add(-2 * time.Second)
			}
			storage := served.Add(-tc.cacheAge)
			u := resourcemetrics.Usage{State: "host", SampledAt: sample, StorageSampledAt: &storage}
			if tc.missingStorage {
				u.StorageSampledAt = nil
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				response := map[string]any{"version": 1, "host": u}
				if tc.noClock {
					w.Header()["Date"] = nil
				} else {
					response["servedAt"] = served
				}
				json.NewEncoder(w).Encode(response)
			}))
			defer srv.Close()
			ep := &portainer.Endpoint{Type: portainer.AgentOnDockerEnvironment, URL: "tcp://" + srv.Listener.Addr().String()}
			start := time.Now()
			got, err := h.policyMetrics(t.Context(), ep, system.Info{})
			if tc.noClock {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, sample, got.SourceSampledAt)
			age := served.Sub(sample)
			if tc.legacy || tc.missingStorage {
				age += 10 * time.Second
			}
			require.False(t, got.SampledAt.Before(start.Add(-age)))
			require.False(t, got.SampledAt.After(time.Now().Add(-age)))
		})
	}
}
