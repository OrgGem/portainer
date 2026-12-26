package client

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/resourcemetrics"
	"github.com/portainer/portainer/pkg/testhelpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const hostMetricsResponse = `{"version":1,"host":{"state":"host","sampledAt":"2026-01-02T03:04:05Z","cpu":{"used":1.5,"total":4},"memory":{"used":512,"total":2048},"pageSize":65536,"memoryPSI":0.75,"oomKills":7}}`

func agentMetricsEndpoint(srv *httptest.Server) *portainer.Endpoint {
	return &portainer.Endpoint{Type: portainer.AgentOnDockerEnvironment, URL: "tcp://" + srv.Listener.Addr().String()}
}

func TestAgentHostMetrics(t *testing.T) {
	for _, tc := range []struct {
		name string
		tls  bool
	}{{"HTTP", false}, {"TLS with trusted CA", true}} {
		t.Run(tc.name, func(t *testing.T) {
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, tc.tls, r.TLS != nil)
				assert.Equal(t, http.MethodGet, r.Method)
				assert.Equal(t, "/host/metrics", r.RequestURI)
				assert.Equal(t, testhelpers.StubPublicKey, r.Header.Get(portainer.PortainerAgentPublicKeyHeader))
				assert.Equal(t, testhelpers.StubSignature, r.Header.Get(portainer.PortainerAgentSignatureHeader))
				assert.Empty(t, r.Header.Get(portainer.PortainerAgentTargetHeader))
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, hostMetricsResponse)
			})
			srv := httptest.NewUnstartedServer(handler)
			if tc.tls {
				srv.StartTLS()
			} else {
				srv.Start()
			}
			defer srv.Close()
			ep := agentMetricsEndpoint(srv)
			ep.URL += "/ignored?unused=1"
			client := NewClientFactory(testhelpers.NewStubSignatureService(), nil)
			if tc.tls {
				ep.TLSConfig.TLS = true
				// A private Agent CA must be explicitly trusted.
				_, err := client.AgentHostMetrics(t.Context(), ep)
				require.Error(t, err)
				ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
				ep.TLSConfig.TLSCACertPath = filepath.Join(t.TempDir(), "ca.pem")
				require.NoError(t, os.WriteFile(ep.TLSConfig.TLSCACertPath, ca, 0600))
			}
			got, err := client.AgentHostMetrics(t.Context(), ep)
			require.NoError(t, err)
			require.Equal(t, "host", got.State)
			require.False(t, got.SampledAt.IsZero())
			require.Equal(t, resourcemetrics.Number(1.5), got.CPU.Used)
			require.Equal(t, resourcemetrics.Number(2048), got.Memory.Total)
			require.Equal(t, 64<<10, got.PageSize)
			require.Equal(t, resourcemetrics.Number(0.75), got.MemoryPSI)
			require.NotNil(t, got.OOMKills)
			require.Equal(t, uint64(7), *got.OOMKills)
		})
	}
}

func TestAgentHostMetricsRejectsBadResponse(t *testing.T) {
	client := NewClientFactory(testhelpers.NewStubSignatureService(), nil)
	for _, tc := range []struct {
		name string
		code int
		body string
	}{
		{"non-200", http.StatusBadGateway, hostMetricsResponse},
		{"missing extension", http.StatusNotFound, "not found"},
		{"malformed JSON", http.StatusOK, `{"version":1,"host":`},
		{"unknown version", http.StatusOK, `{"version":2,"host":{"state":"host"}}`},
		{"wrong metric scope", http.StatusOK, `{"version":1,"host":{"state":"container"}}`},
		{"invalid counter", http.StatusOK, `{"version":1,"host":{"state":"host","oomKills":-1}}`},
		{"response exceeds limit", http.StatusOK, strings.Repeat(" ", 2<<20) + hostMetricsResponse},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.code)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			got, err := client.AgentHostMetrics(t.Context(), agentMetricsEndpoint(srv))
			require.ErrorContains(t, err, "Agent host metrics unavailable")
			require.Equal(t, resourcemetrics.Usage{}, got)
		})
	}
}

func TestAgentHostMetricsDoesNotFollowRedirects(t *testing.T) {
	var forwarded atomic.Bool
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		forwarded.Store(true)
		_, _ = io.WriteString(w, hostMetricsResponse)
	}))
	defer destination.Close()
	agent := httptest.NewServer(http.RedirectHandler(destination.URL, http.StatusTemporaryRedirect))
	defer agent.Close()
	client := NewClientFactory(testhelpers.NewStubSignatureService(), nil)
	_, err := client.AgentHostMetrics(t.Context(), agentMetricsEndpoint(agent))
	require.Error(t, err)
	require.False(t, forwarded.Load())
}

func TestAgentHostMetricsPreflight(t *testing.T) {
	var contacted atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		contacted.Store(true)
		_, _ = io.WriteString(w, hostMetricsResponse)
	}))
	defer srv.Close()
	client := NewClientFactory(testhelpers.NewStubSignatureService(), nil)
	for _, ep := range []*portainer.Endpoint{
		{Type: portainer.DockerEnvironment, URL: srv.URL},
		{Type: portainer.AgentOnDockerEnvironment, URL: "tcp:///missing-host"},
		{Type: portainer.AgentOnDockerEnvironment, URL: "tcp://user@" + srv.Listener.Addr().String()},
	} {
		_, err := client.AgentHostMetrics(t.Context(), ep)
		require.ErrorContains(t, err, "invalid Agent address")
	}
	ep := agentMetricsEndpoint(srv)
	_, err := NewClientFactory(testhelpers.NewFailingSignatureService(), nil).AgentHostMetrics(t.Context(), ep)
	require.Error(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = client.AgentHostMetrics(ctx, ep)
	require.ErrorIs(t, err, context.Canceled)
	require.False(t, contacted.Load())
}

func TestAgentHostMetricsUsesSampleAgeAcrossClockSkew(t *testing.T) {
	for _, skew := range []time.Duration{-2 * time.Hour, 2 * time.Hour} {
		for _, age := range []time.Duration{12 * time.Second, 60 * time.Second} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				now := time.Now().Add(skew)
				json.NewEncoder(w).Encode(map[string]any{"version": 1, "servedAt": now, "host": resourcemetrics.Usage{State: "host", SampledAt: now.Add(-age)}})
			}))
			c := NewClientFactory(testhelpers.NewStubSignatureService(), nil)
			sample, err := c.AgentHostMetrics(t.Context(), agentMetricsEndpoint(srv))
			srv.Close()
			require.NoError(t, err)
			require.WithinDuration(t, time.Now().Add(-age), sample.SampledAt, time.Second)
			require.WithinDuration(t, time.Now().Add(skew-age), sample.SourceSampledAt, time.Second)
		}
	}
}

func TestAgentHostMemoryBypassesCachedSample(t *testing.T) {
	for _, tc := range []string{"valid", "legacy", "stale", "invalid"} {
		t.Run(tc, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "/host/metrics", r.URL.Path)
				assert.Equal(t, "admission", r.URL.Query().Get("view"))
				assert.Equal(t, testhelpers.StubSignature, r.Header.Get(portainer.PortainerAgentSignatureHeader))
				if tc == "legacy" {
					_, _ = io.WriteString(w, hostMetricsResponse)
					return
				}
				sample := r.URL.Query().Get("sample")
				if tc == "stale" {
					sample = "42"
				}
				available := "256"
				if tc == "invalid" {
					available = "2048"
				}
				_, _ = io.WriteString(w, `{"sample":`+sample+`,"memory":{"total":1024,"available":`+available+`}}`)
			}))
			defer srv.Close()
			factory := NewClientFactory(testhelpers.NewStubSignatureService(), nil)
			m, err := factory.AgentHostMemory(t.Context(), agentMetricsEndpoint(srv))
			if tc == "valid" {
				require.NoError(t, err)
				require.EqualValues(t, 256, m.Available)
			} else {
				require.Error(t, err)
				require.Zero(t, m)
			}
		})
	}
}
