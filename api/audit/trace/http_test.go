package trace

import (
	"bufio"
	"encoding/json"
	"github.com/portainer/portainer/pkg/buildtrace"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/portainer/portainer/api/audit"
	"github.com/stretchr/testify/require"
)

func TestClassifyOnlyFixedSafeOperations(t *testing.T) {
	for _, tc := range []struct{ method, path, action string }{
		{"POST", "/api/stacks/webhooks/dont-store-secret?token=dont-store-secret", "webhook.invoke"},
		{"POST", "/api/endpoints/3/docker/v1.48/containers/abc123/kill?signal=dont-store-secret", "container.kill"},
		{"POST", "/api/endpoints/3/docker/containers/create?name=dont-store-secret", "container.create"},
		{"POST", "/api/endpoints/3/docker/networks/blue/connect", "network.connect"},
		{"POST", "/api/endpoints/3/docker/v2/browse/mkdir?path=dont-store-secret", "volume.mkdir"},
		{"PUT", "/api/endpoints/3/docker/v2/browse/text?path=dont-store-secret", "volume.edit"},
		{"DELETE", "/api/endpoints/3/docker/v1/browse/test/delete?path=dont-store-secret", "volume.delete"},
		{"POST", "/api/endpoints/3/docker/v2/browse/put?filename=dont-store-secret", "volume.put"},
		{"GET", "/api/endpoints/3/docker/v1.48/containers/abc123/stats", ""},
		{"GET", "/api/websocket/browser?id=abcdef&port=3000&path=/private", "container.browser"},
		{"GET", "/api/websocket/exec?jwt=dont-store-secret", "container.exec.start"},
		{"GET", "/api/websocket/attach?jwt=dont-store-secret", "container.attach"},
		{"POST", "/api/stacks/log-mappings/collector?action=dont-store-secret", "vector.change"},
		{"POST", "/api/gitops/credentials/3/assign", "git_credential.assign"},
		{"DELETE", "/api/users/1/tokens/2", "api_token.delete"},
		{"POST", "/api/roles/preview", ""},
		{"POST", "/api/auth", ""},
		{"GET", "/api/useractivity/audit/events", ""},
		{"POST", "/api/useractivity/audit/vector/test", ""},
		{"GET", "/api/endpoints/1/monitoring/metrics", ""},
		{"GET", "/api/endpoints/1/topology", ""},
		{"POST", "/api/endpoints/3/docker/v1.48/containers/abc123/dont-store-secret", ""},
	} {
		t.Run(tc.path, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, tc.path, nil)
			got := classify(r)
			require.Equal(t, tc.action, got.Action)
			raw, err := json.Marshal(got)
			require.NoError(t, err)
			require.NotContains(t, string(raw), "dont-store-secret")
		})
	}
}

func TestCapturePreservesStreamingAndDenials(t *testing.T) {
	for code, want := range map[int]string{200: "succeeded", 202: "accepted", 403: "denied", 500: "failed", 502: "unknown", 504: "unknown"} {
		r := httptest.NewRequest("POST", "/api/endpoints/4/docker/containers/123/start?token=dont-store-secret", strings.NewReader("dont-store-secret"))
		r.Header.Set("Authorization", "Bearer dont-store-secret")
		r.Header.Set("X-Forwarded-For", "1.2.3.4")
		var rows []audit.Event
		rr := httptest.NewRecorder()
		capture(rr, r, func(w http.ResponseWriter, r *http.Request) {
			Identify(r.Context(), 7, "Alice", true)
			b, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			require.Equal(t, "dont-store-secret", string(b))
			w.WriteHeader(code)
			w.(http.Flusher).Flush()
			_, _ = w.Write(b)
		}, classify(r), func(e audit.Event) { rows = append(rows, e) })
		require.Equal(t, code, rr.Code)
		require.Equal(t, "dont-store-secret", rr.Body.String())
		require.True(t, rr.Flushed)
		require.Len(t, rows, 1)
		require.Equal(t, want, rows[0].Result)
		require.Equal(t, "123", rows[0].ContainerID)
		require.Equal(t, 4, rows[0].EnvironmentID)
		require.Equal(t, audit.Actor{ID: 7, Type: "api_token", Name: "Alice"}, rows[0].Actor)
		require.NotEqual(t, "1.2.3.4", rows[0].Origin)
		raw, err := json.Marshal(rows)
		require.NoError(t, err)
		require.NotContains(t, string(raw), "dont-store-secret")
	}
}

type hijacking struct{ *httptest.ResponseRecorder }

func (h hijacking) Hijack() (net.Conn, *bufio.ReadWriter, error) { return nil, nil, nil }

func TestCaptureSessionAndOperationOwnership(t *testing.T) {
	r := httptest.NewRequest("GET", "/api/websocket/exec", nil)
	var rows []audit.Event
	emit := func(e audit.Event) { rows = append(rows, e) }
	capture(hijacking{httptest.NewRecorder()}, r, func(w http.ResponseWriter, r *http.Request) {
		_, _, err := w.(http.Hijacker).Hijack()
		require.NoError(t, err)
		require.Len(t, rows, 1)
	}, classify(r), emit)
	require.Len(t, rows, 2)
	require.Equal(t, "container.exec.start.open", rows[0].Action)
	require.Equal(t, "container.exec.start.close", rows[1].Action)
	require.Equal(t, rows[0].ID, rows[1].ParentEventID)
	require.Equal(t, "unknown", rows[1].Result)

	capture(httptest.NewRecorder(), r, func(w http.ResponseWriter, r *http.Request) {
		Handled(r.Context())
	}, classify(r), emit)
	require.Len(t, rows, 2)
}

func TestAuditOperatesOnCommittedEventsOnly(t *testing.T) {
	cfg := audit.Defaults()
	cfg.Enabled = true
	store, err := audit.Open(t.Context(), t.TempDir(), cfg, nil)
	require.NoError(t, err)
	defer store.Close()
	audit.Activate(store)
	defer audit.Activate(nil)
	invoke := func(method, path string) {
		Serve(httptest.NewRecorder(), httptest.NewRequest(method, path, nil), func(w http.ResponseWriter, r *http.Request) {
			Identify(r.Context(), 9, "Ops", false)
			w.WriteHeader(http.StatusOK)
		})
	}
	invoke("POST", "/api/endpoints/7/docker/containers/123/start")
	invoke("GET", "/api/docker/7/containers/123/logs")
	cfg.Categories = append(cfg.Categories, "read")
	store.Apply(cfg)
	invoke("GET", "/api/docker/7/containers/123/logs")
	invoke("GET", "/api/endpoints/7/docker/containers/123/stats")
	invoke("GET", "/api/useractivity/audit/status")
	// Simulate detached work. A plain Agent context has no observer.
	buildtrace.Stage(t.Context(), "build.run", "accepted", "")
	ctx := WithOperation(t.Context(), audit.Event{Actor: audit.Actor{Type: "gitops"}, CorrelationID: "corr", RunID: "run", EnvironmentID: 8})
	buildtrace.Stage(ctx, "build.capacity", "waiting", "host_capacity")
	require.Eventually(t, func() bool { return store.Status().Count == 3 }, 4*time.Second, 25*time.Millisecond)
	stages, err := store.Query(t.Context(), audit.Filter{CorrelationID: "corr"}, store.Tail("activity"), 10)
	require.NoError(t, err)
	require.Len(t, stages.Items, 1)
	require.Equal(t, "waiting", stages.Items[0].Result)
	require.Equal(t, "run", stages.Items[0].RunID)
	require.Equal(t, "host_capacity", stages.Items[0].ReasonCode)
	page, err := store.Query(t.Context(), audit.Filter{EnvironmentID: 7}, store.Tail("activity"), 10)
	require.NoError(t, err)
	require.Len(t, page.Items, 2)
	require.Equal(t, "container.logs", page.Items[0].Action)
	require.Equal(t, "container.start", page.Items[1].Action)
}

func BenchmarkCaptureUnpersisted(b *testing.B) {
	r := httptest.NewRequest("POST", "/api/endpoints/3/docker/containers/abc/restart", nil)
	h := func(w http.ResponseWriter, r *http.Request) {
		Identify(r.Context(), 5, "ops", false)
		w.WriteHeader(204)
	}
	rr := httptest.NewRecorder()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		capture(rr, r, h, classify(r), func(audit.Event) {})
	}
}

func TestAnonymousRejectionsAreSampled(t *testing.T) {
	previous := anonymous
	anonymous = newSampler()
	t.Cleanup(func() { anonymous = previous })

	var rows []audit.Event
	send := func(status, userID int) {
		r := httptest.NewRequest(http.MethodPost, "/api/users", nil)
		capture(httptest.NewRecorder(), r, func(w http.ResponseWriter, r *http.Request) {
			if userID > 0 {
				Identify(r.Context(), userID, "Alice", false)
			}
			w.WriteHeader(status)
		}, classify(r), func(e audit.Event) { rows = append(rows, e) })
	}

	for range 500 {
		send(http.StatusUnauthorized, 0)
		send(http.StatusNotFound, 0)
	}
	require.Len(t, rows, 10)

	// Signed in users and anonymous requests that did something are all kept.
	for range 20 {
		send(http.StatusForbidden, 7)
	}
	send(http.StatusNoContent, 0)
	require.Len(t, rows, 31)
}

func TestSamplerReportsWhatItSkipped(t *testing.T) {
	s := newSampler()
	now := time.Now()
	for range 10 {
		_, ok := s.allow(now)
		require.True(t, ok)
	}
	for range 25 {
		_, ok := s.allow(now)
		require.False(t, ok)
	}
	skipped, ok := s.allow(now.Add(time.Minute))
	require.True(t, ok)
	require.Equal(t, uint64(25), skipped)
	_, ok = s.allow(now.Add(time.Minute))
	require.False(t, ok)
}
