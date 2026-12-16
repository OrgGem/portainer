package endpoints

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/resourcemetrics"
	"github.com/stretchr/testify/require"
)

func TestMetricsInspectIsNotCached(t *testing.T) {
	allowed := true
	calls := 0
	reader := metricsReader{r: httptest.NewRequest("GET", "/metrics", nil), cache: resourcemetrics.NewCache(), proxy: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if !allowed {
			w.WriteHeader(403)
			return
		}
		_, _ = w.Write([]byte(`{"Id":"test","Config":{"Env":["SECRET=hidden"]}}`))
	})}
	var inspect resourcemetrics.Inspect
	_, err := reader.read("/containers/test/json", &inspect, 0)
	require.NoError(t, err)
	require.Equal(t, "test", inspect.ID)
	allowed = false
	_, err = reader.read("/containers/test/json", &inspect, 0)
	require.Error(t, err)
	require.Equal(t, 2, calls)
}

func TestLocalHostMetricsNeverAppliedToRemoteOrAgent(t *testing.T) {
	t.Setenv("PORTAINER_METRICS_HOST_ROOT", "/host")
	t.Setenv("PORTAINER_METRICS_ENDPOINT_URL", "")
	require.Equal(t, "/host", localMetricsRoot(&portainer.Endpoint{Type: portainer.DockerEnvironment, URL: "unix:///var/run/docker.sock"}))
	for _, ep := range []*portainer.Endpoint{{Type: portainer.DockerEnvironment, URL: "tcp://remote:2375"}, {Type: portainer.AgentOnDockerEnvironment, URL: "unix:///var/run/docker.sock"}} {
		require.Empty(t, localMetricsRoot(ep))
	}
}

func TestMetricsRecorderBoundAndCachedMeasurements(t *testing.T) {
	w := &metricsRecorder{header: make(http.Header)}
	_, err := w.Write(make([]byte, 8<<20+1))
	require.Error(t, err)
	require.True(t, w.overflow)
	calls := 0
	r := metricsReader{r: httptest.NewRequest("GET", "/metrics", nil), cache: resourcemetrics.NewCache(), proxy: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; _, _ = w.Write([]byte(`{"NCPU":2}`)) })}
	var info resourcemetrics.Info
	for i := 0; i < 2; i++ {
		_, err = r.read("/info", &info, time.Second)
		require.NoError(t, err)
	}
	require.Equal(t, 1, calls)
	require.Equal(t, 2, info.NCPU)
}

func TestReadWithBoundedWaitPopulatesCacheInBackground(t *testing.T) {
	var calls atomic.Int32
	done := make(chan struct{})
	r := metricsReader{
		r:     httptest.NewRequest("GET", "/metrics", nil),
		cache: resourcemetrics.NewCache(),
		proxy: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			calls.Add(1)
			time.Sleep(150 * time.Millisecond)
			_, _ = w.Write([]byte(`{"Containers":[],"Volumes":[]}`))
			close(done)
		}),
	}
	var disk resourcemetrics.DiskUsage
	shortCtx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	_, err := r.readCtx(shortCtx, "/system/df?type=container&type=volume", &disk, 60*time.Second, 5*time.Second)
	require.ErrorIs(t, err, context.DeadlineExceeded)

	// Background singleflight completes and caches the result for the next caller.
	<-done
	time.Sleep(20 * time.Millisecond)
	_, err = r.readCtx(t.Context(), "/system/df?type=container&type=volume", &disk, 60*time.Second, 5*time.Second)
	require.NoError(t, err)
	require.EqualValues(t, 1, calls.Load())
}

func TestMetricsRecoversFromReverseProxyErrAbortHandler(t *testing.T) {
	// Upstream serves >8 MiB body; ReverseProxy panics with http.ErrAbortHandler when
	// metricsRecorder returns an overflow write error under http.ServerContextKey.
	bigUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"pad":"` + strings.Repeat("a", 8<<20+128) + `"}`))
	}))
	defer bigUpstream.Close()

	u, err := url.Parse(bigUpstream.URL)
	require.NoError(t, err)
	rp := httputil.NewSingleHostReverseProxy(u)

	req := httptest.NewRequest("GET", "/metrics", nil).WithContext(
		context.WithValue(t.Context(), http.ServerContextKey, &http.Server{}),
	)
	reader := metricsReader{r: req, cache: resourcemetrics.NewCache(), proxy: rp}
	var out map[string]any
	_, err = reader.read("/big", &out, 30*time.Second)
	require.ErrorContains(t, err, "metrics response too large")

	// Upstream closes connection mid-body -> ReverseProxy panics http.ErrAbortHandler.
	abortUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"partial":`))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		if hj, ok := w.(http.Hijacker); ok {
			if conn, _, err := hj.Hijack(); err == nil {
				_ = conn.Close()
			}
		}
	}))
	defer abortUpstream.Close()

	u2, err := url.Parse(abortUpstream.URL)
	require.NoError(t, err)
	reader2 := metricsReader{r: req, cache: resourcemetrics.NewCache(), proxy: httputil.NewSingleHostReverseProxy(u2)}
	_, err = reader2.read("/abort", &out, 30*time.Second)
	require.Error(t, err)
}

func TestMetricsRejectsTruncatedJSONFromLocalProxy(t *testing.T) {
	calls := 0
	cache := resourcemetrics.NewCache()
	reader := metricsReader{
		r:     httptest.NewRequest("GET", "/metrics", nil),
		cache: cache,
		proxy: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			if calls == 1 {
				_, _ = w.Write([]byte(`{"NCPU":`)) // truncated
				return
			}
			_, _ = w.Write([]byte(`{"NCPU":4}`))
		}),
	}
	var info resourcemetrics.Info
	_, err := reader.read("/info", &info, 30*time.Second)
	require.ErrorContains(t, err, "incomplete metrics response")
	// Second call must NOT receive cached truncated bytes.
	_, err = reader.read("/info", &info, 30*time.Second)
	require.NoError(t, err)
	require.Equal(t, 4, info.NCPU)
	require.Equal(t, 2, calls)
}

func TestMetricsSlowPoolIsolationStaleWhileRevalidateAndCooldown(t *testing.T) {
	cache := resourcemetrics.NewCache()
	release := make(chan struct{})
	var dfCalls atomic.Int32
	dfOpts := resourcemetrics.GetOptions{
		TTL:      40 * time.Millisecond,
		StaleTTL: 5 * time.Second,
		NegTTL:   200 * time.Millisecond,
		Slow:     true,
	}

	// Fill all 3 slow slots with blocked /system/df fetches.
	for i := 0; i < 3; i++ {
		key := string(rune('a' + i))
		go func() {
			_, _ = cache.GetWithOptions(t.Context(), "df:"+key, dfOpts, func() ([]byte, error) {
				<-release
				return []byte(`{}`), nil
			})
		}()
	}
	time.Sleep(20 * time.Millisecond)

	// Fast pool reads must NOT be starved by slow /system/df pool!
	fastCtx, fastCancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer fastCancel()
	s, err := cache.Get(fastCtx, "fast:info", time.Second, func() ([]byte, error) {
		return []byte(`{"NCPU":8}`), nil
	})
	require.NoError(t, err)
	require.Equal(t, `{"NCPU":8}`, string(s.Data))
	close(release)

	// Populate stale-while-revalidate entry, let TTL expire, verify stale returned immediately while refresh runs.
	s1, err := cache.GetWithOptions(t.Context(), "df:swr", dfOpts, func() ([]byte, error) {
		dfCalls.Add(1)
		return []byte(`{"v":1}`), nil
	})
	require.NoError(t, err)
	require.Equal(t, `{"v":1}`, string(s1.Data))
	time.Sleep(60 * time.Millisecond)

	refreshed := make(chan struct{})
	s2, err := cache.GetWithOptions(t.Context(), "df:swr", dfOpts, func() ([]byte, error) {
		dfCalls.Add(1)
		time.Sleep(30 * time.Millisecond)
		close(refreshed)
		return []byte(`{"v":2}`), nil
	})
	require.NoError(t, err)
	require.Equal(t, `{"v":1}`, string(s2.Data), "should serve stale data immediately without waiting")
	<-refreshed
	time.Sleep(15 * time.Millisecond)
	s3, err := cache.GetWithOptions(t.Context(), "df:swr", dfOpts, func() ([]byte, error) {
		dfCalls.Add(1)
		return []byte(`{"v":3}`), nil
	})
	require.NoError(t, err)
	require.Equal(t, `{"v":2}`, string(s3.Data))
	require.EqualValues(t, 2, dfCalls.Load())
}
