package client

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/crypto"
	"github.com/portainer/portainer/pkg/memorypriority"
	"github.com/portainer/portainer/pkg/memorypriority/wire"
	"github.com/portainer/portainer/pkg/testhelpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testMemoryPolicy() memorypriority.Policy {
	return memorypriority.Policy{
		Mode:                  "observe",
		ThresholdsMiB:         memorypriority.Thresholds{Standard: 4096, Priority: 2048, LastResort: 1024, RecoverAbove: 5120},
		RecoveryStableSeconds: 60,
		KeepOrder: []memorypriority.Rule{
			{Target: memorypriority.Target{Scope: "service", Value: "shop/api"}, Tier: "priority", MinRunning: 1},
			{Target: memorypriority.Target{Scope: "service", Value: "shop/worker"}, Tier: "priority"},
		},
	}
}

func TestSyncMemoryPriorityRequiresEffectivePolicyReceipt(t *testing.T) {
	signer := crypto.NewECDSAService("test-secret")
	_, _, err := signer.GenerateKeyPair()
	require.NoError(t, err)
	c := NewClientFactory(signer, nil)
	for _, tc := range []string{"confirmed", "legacy", "empty", "other daemon", "stale revision", "stale nonce", "unsupported version", "wrong order", "trailing", "too large", "redirect", "conflict"} {
		t.Run(tc, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, wire.Path, r.RequestURI)
				assert.Equal(t, http.MethodPut, r.Method)
				assert.Equal(t, "no-store", r.Header.Get("Cache-Control"))
				var req wire.Update
				if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&req)) {
					return
				}
				assert.NoError(t, req.Validate())
				assert.Equal(t, "daemon", req.DaemonID)
				assert.EqualValues(t, 12, req.Revision)
				assert.Equal(t, testMemoryPolicy(), req.Policy)
				switch tc {
				case "legacy":
					w.WriteHeader(http.StatusNotFound)
					return
				case "redirect":
					w.Header().Set("Location", "/redirect")
					w.WriteHeader(http.StatusTemporaryRedirect)
					return
				case "empty":
					w.WriteHeader(http.StatusOK)
					return
				case "conflict":
					w.WriteHeader(http.StatusConflict)
					return
				case "other daemon":
					req.DaemonID = "alias"
				case "stale revision":
					req.Revision--
				case "stale nonce":
					req.Nonce = strings.Repeat("0", 2*wire.NonceBytes)
				case "unsupported version":
					req.Version++
				case "wrong order":
					rules := req.Policy.KeepOrder
					rules[0], rules[1] = rules[1], rules[0]
				}
				ack, err := req.Receipt()
				assert.NoError(t, err)
				assert.NoError(t, json.NewEncoder(w).Encode(ack))
				switch tc {
				case "trailing":
					_, _ = io.WriteString(w, "{}")
				case "too large":
					_, _ = io.WriteString(w, strings.Repeat(" ", 8192))
				}
			}))
			defer srv.Close()
			err := c.SyncMemoryPriority(t.Context(), agentMetricsEndpoint(srv), "daemon", 12, testMemoryPolicy())
			switch tc {
			case "confirmed":
				require.NoError(t, err)
			case "legacy":
				require.ErrorContains(t, err, "Update the Companion Agent")
			default:
				require.Error(t, err)
			}
		})
	}
}

func TestSyncMemoryPriorityRejectsInvalidRequest(t *testing.T) {
	signer := crypto.NewECDSAService("")
	_, _, err := signer.GenerateKeyPair()
	require.NoError(t, err)
	c := NewClientFactory(signer, nil)
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("invalid request reached Agent") }))
	defer srv.Close()
	ep := agentMetricsEndpoint(srv)
	p := testMemoryPolicy()
	for _, endpoint := range []*portainer.Endpoint{nil, {Type: portainer.DockerEnvironment, URL: ep.URL}, {Type: portainer.AgentOnDockerEnvironment, URL: "tcp://user:pw@localhost:9001"}} {
		require.Error(t, c.SyncMemoryPriority(t.Context(), endpoint, "daemon", 1, p))
	}
	require.Error(t, c.SyncMemoryPriority(t.Context(), ep, "", 1, p))
	require.Error(t, c.SyncMemoryPriority(t.Context(), ep, "daemon", 0, p))
	require.Error(t, c.SyncMemoryPriority(t.Context(), ep, "daemon", 1, memorypriority.Policy{}))
	p.Mode = "disabled"
	require.Error(t, c.SyncMemoryPriority(t.Context(), ep, "daemon", 1, p))
	require.Error(t, NewClientFactory(testhelpers.NewFailingSignatureService(), nil).SyncMemoryPriority(t.Context(), ep, "daemon", 1, testMemoryPolicy()))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, c.SyncMemoryPriority(ctx, ep, "daemon", 1, testMemoryPolicy()), context.Canceled)
}
