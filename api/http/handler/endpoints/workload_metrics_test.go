package endpoints

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	rm "github.com/portainer/portainer/api/docker/resourcemetrics"
	"github.com/stretchr/testify/require"
)

func TestWorkloadRates(t *testing.T) {
	var inspect rm.Inspect
	inspect.State.Running = true
	inspect.State.StartedAt = "start"
	stats := func(at int64, n uint64) rm.Stats {
		var s rm.Stats
		require.NoError(t, json.Unmarshal(fmt.Appendf(nil, `{"networks":{"eth0":{"rx_bytes":%d,"tx_bytes":%d}},"blkio_stats":{"io_service_bytes_recursive":[{"Major":8,"Minor":1,"Op":"Read","Value":%d},{"Major":8,"Minor":1,"Op":"Write","Value":%d}]}}`, n, n*2, n*3, n*4), &s))
		s.Read = time.Unix(at, 0)
		s.CPU.OnlineCPUs = 4
		s.CPU.SystemCPUUsage = 1000
		s.PreviousCPU.SystemCPUUsage = 500
		s.CPU.CPUUsage.TotalUsage = 125
		s.Memory.Limit = 1000
		s.Memory.Usage = 500
		s.Memory.Stats = map[string]uint64{"inactive_file": 100}
		return s
	}
	first, before := measure(inspect, rm.Info{}, stats(10, 100), observation{})
	require.Nil(t, first.RX)
	current, _ := measure(inspect, rm.Info{}, stats(50, 180), before)
	require.Equal(t, 1., *current.CPU)
	require.Equal(t, 400., *current.Memory)
	require.Equal(t, 2., *current.RX)
	require.Equal(t, 4., *current.TX)
	require.Equal(t, 6., *current.Read)
	require.Equal(t, 8., *current.Write)
	reset, _ := measure(inspect, rm.Info{}, stats(80, 50), before)
	require.Nil(t, reset.Read)
	require.Nil(t, rate(counters{"eth0": 20}, counters{"eth1": 30}, 2))
	require.Nil(t, rate(counters{"eth0": 20}, counters{"eth0": 30}, 0))
	inspect.State.StartedAt = "restarted"
	restarted, _ := measure(inspect, rm.Info{CgroupDriver: "none"}, stats(100, 500), before)
	require.Nil(t, restarted.RX)
	require.Nil(t, restarted.CPU)
	require.Nil(t, restarted.Memory)
}

func TestWorkloadBatch(t *testing.T) {
	for _, size := range []int{1, 30, 100} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			var calls, active, peak atomic.Int32
			var list []dockerWorkload
			for i := 0; i < size; i++ {
				list = append(list, dockerWorkload{ID: fmt.Sprintf("%064x", i), State: "running", Names: []string{fmt.Sprintf("/app-%d", i)}, Labels: map[string]string{"secret": "never-include", "com.docker.compose.project": "app", "com.docker.compose.service": "web"}})
			}
			m := &metricsReader{key: "user-1", cache: rm.NewCache(), r: httptest.NewRequest("GET", "/", nil), proxy: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/containers/json":
					_ = json.NewEncoder(w).Encode(list)
				case r.URL.Path == "/info":
					_, _ = w.Write([]byte(`{"OSType":"linux","NCPU":4}`))
				case strings.HasSuffix(r.URL.Path, "/json"):
					_, _ = fmt.Fprintf(w, `{"Id":"%s","State":{"Running":true,"StartedAt":"2024-01-01T00:00:00Z"}}`, strings.Split(r.URL.Path, "/")[2])
				case strings.HasSuffix(r.URL.Path, "/stats"):
					calls.Add(1)
					n := active.Add(1)
					defer active.Add(-1)
					for old := peak.Load(); n > old && !peak.CompareAndSwap(old, n); old = peak.Load() {
					}
					time.Sleep(time.Millisecond)
					_, _ = fmt.Fprintf(w, `{"read":"%s","memory_stats":{"usage":100,"limit":1000}}`, time.Now().UTC().Format(time.RFC3339Nano))
				default:
					t.Errorf("unexpected Docker operation %v", r.URL)
				}
			})}
			var c workloadCache
			first, at, err := c.workloads(m, rm.Info{OSType: "linux", NCPU: 4})
			require.NoError(t, err)
			require.Len(t, first, size)
			require.EqualValues(t, min(size, 30), calls.Load())
			require.LessOrEqual(t, peak.Load(), int32(3))
			require.NotNil(t, first[0].Usage)
			data, _ := json.Marshal(first)
			require.NotContains(t, string(data), "never-include")
			require.Equal(t, "app", first[0].Project)
			// Revoking access upstream immediately removes an ID from a cached batch.
			saved := list
			list = list[1:]
			second, next, err := c.workloads(m, rm.Info{OSType: "linux", NCPU: 4})
			require.NoError(t, err)
			require.Equal(t, at, next)
			require.Len(t, second, size-1)
			require.EqualValues(t, min(size, 30), calls.Load())
			if size > 30 {
				require.Nil(t, first[30].Usage)
				list = saved
				batch := c.entries[m.key]
				batch.at = time.Now().Add(-31 * time.Second)
				c.entries[m.key] = batch
				rotated, _, err := c.workloads(m, rm.Info{OSType: "linux", NCPU: 4})
				require.NoError(t, err)
				require.Nil(t, rotated[0].Usage)
				require.NotNil(t, rotated[30].Usage)
				require.EqualValues(t, 60, calls.Load())
			}
		})
	}
}

func TestWorkloadSampleDetachesFromCancelledLeader(t *testing.T) {
	id := fmt.Sprintf("%064x", 1)
	list := []dockerWorkload{{ID: id, State: "running", Names: []string{"/app-1"}}}
	started := make(chan struct{})
	release := make(chan struct{})
	proxy := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/containers/json":
			_ = json.NewEncoder(w).Encode(list)
		case strings.HasSuffix(r.URL.Path, "/json"):
			_, _ = fmt.Fprintf(w, `{"Id":"%s","State":{"Running":true,"StartedAt":"2024-01-01T00:00:00Z"}}`, id)
		case strings.HasSuffix(r.URL.Path, "/stats"):
			select {
			case <-started:
			default:
				close(started)
			}
			<-release
			_, _ = fmt.Fprintf(w, `{"read":"%s","memory_stats":{"usage":100,"limit":1000}}`, time.Now().UTC().Format(time.RFC3339Nano))
		}
	})
	var c workloadCache
	cache := rm.NewCache()

	ctx1, cancel1 := context.WithCancel(t.Context())
	m1 := &metricsReader{key: "u1", cache: cache, r: httptest.NewRequest("GET", "/", nil).WithContext(ctx1), proxy: proxy}
	errCh := make(chan error, 1)
	go func() {
		_, _, err := c.workloads(m1, rm.Info{OSType: "linux", NCPU: 4})
		errCh <- err
	}()
	<-started
	// Cancel leader before stats finish; follower should still receive a valid sample.
	cancel1()
	require.ErrorIs(t, <-errCh, context.Canceled)
	close(release)

	m2 := &metricsReader{key: "u1", cache: cache, r: httptest.NewRequest("GET", "/", nil).WithContext(t.Context()), proxy: proxy}
	rows, _, err := c.workloads(m2, rm.Info{OSType: "linux", NCPU: 4})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.NotNil(t, rows[0].Usage)
}

func TestWorkloadPartialBatchReturnsOKBeforeHandlerDeadline(t *testing.T) {
	var list []dockerWorkload
	for i := 0; i < 30; i++ {
		list = append(list, dockerWorkload{ID: fmt.Sprintf("%064x", i), State: "running", Names: []string{fmt.Sprintf("/svc-%d", i)}})
	}
	proxy := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/containers/json":
			_ = json.NewEncoder(w).Encode(list)
		case strings.HasSuffix(r.URL.Path, "/json"):
			_, _ = fmt.Fprintf(w, `{"Id":"%s","State":{"Running":true,"StartedAt":"2024-01-01T00:00:00Z"}}`, strings.Split(r.URL.Path, "/")[2])
		case strings.HasSuffix(r.URL.Path, "/stats"):
			// Slow enough that 30 containers cannot all finish in the 2s batch window.
			time.Sleep(450 * time.Millisecond)
			_, _ = fmt.Fprintf(w, `{"read":"%s","memory_stats":{"usage":100,"limit":1000}}`, time.Now().UTC().Format(time.RFC3339Nano))
		}
	})
	var c workloadCache
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	m := &metricsReader{key: "u-slow", cache: rm.NewCache(), r: httptest.NewRequest("GET", "/", nil).WithContext(ctx), proxy: proxy}

	rows, at, err := c.workloads(m, rm.Info{OSType: "linux", NCPU: 4})
	require.NoError(t, err)
	require.False(t, at.IsZero())
	require.Len(t, rows, 30)
	measured := 0
	for _, r := range rows {
		if r.Usage != nil {
			measured++
		}
	}
	require.Greater(t, measured, 0)
	require.Less(t, measured, 30)
	// Cursor advances only by the contiguous completed prefix instead of jumping by all 30.
	require.Greater(t, c.entries[m.key].cursor, 0)
	require.LessOrEqual(t, c.entries[m.key].cursor, measured)
}

func TestWorkloadTimeoutWithZeroSamplesReturnsErrorAndCursorPreservesHungSlot(t *testing.T) {
	id0 := fmt.Sprintf("%064x", 0)
	id1 := fmt.Sprintf("%064x", 1)
	id2 := fmt.Sprintf("%064x", 2)
	list := []dockerWorkload{
		{ID: id0, State: "running", Names: []string{"/hung-0"}},
		{ID: id1, State: "running", Names: []string{"/fast-1"}},
		{ID: id2, State: "running", Names: []string{"/fast-2"}},
	}

	// Case 1: All containers time out -> 0 samples returns error instead of 200 OK empty.
	allHang := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/containers/json":
			_ = json.NewEncoder(w).Encode(list)
		case strings.HasSuffix(r.URL.Path, "/json"):
			_, _ = fmt.Fprintf(w, `{"Id":"%s","State":{"Running":true,"StartedAt":"2024-01-01T00:00:00Z"}}`, strings.Split(r.URL.Path, "/")[2])
		case strings.HasSuffix(r.URL.Path, "/stats"):
			<-r.Context().Done()
		}
	})
	var c1 workloadCache
	ctx1, cancel1 := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel1()
	m1 := &metricsReader{key: "u-hang", cache: rm.NewCache(), r: httptest.NewRequest("GET", "/", nil).WithContext(ctx1), proxy: allHang}
	_, _, err := c1.workloads(m1, rm.Info{OSType: "linux", NCPU: 4})
	require.ErrorIs(t, err, context.DeadlineExceeded)

	// Case 2: Slot 0 hangs while slots 1 & 2 succeed -> cursor stays at 0 so slot 0 is not skipped.
	slot0Hang := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/containers/json":
			_ = json.NewEncoder(w).Encode(list)
		case strings.HasSuffix(r.URL.Path, "/json"):
			_, _ = fmt.Fprintf(w, `{"Id":"%s","State":{"Running":true,"StartedAt":"2024-01-01T00:00:00Z"}}`, strings.Split(r.URL.Path, "/")[2])
		case strings.HasSuffix(r.URL.Path, "/stats"):
			if strings.Contains(r.URL.Path, id0) {
				<-r.Context().Done()
				return
			}
			_, _ = fmt.Fprintf(w, `{"read":"%s","memory_stats":{"usage":100,"limit":1000}}`, time.Now().UTC().Format(time.RFC3339Nano))
		}
	})
	var c2 workloadCache
	ctx2, cancel2 := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel2()
	m2 := &metricsReader{key: "u-partial", cache: rm.NewCache(), r: httptest.NewRequest("GET", "/", nil).WithContext(ctx2), proxy: slot0Hang}
	rows, _, err := c2.workloads(m2, rm.Info{OSType: "linux", NCPU: 4})
	require.NoError(t, err)
	require.Nil(t, rows[0].Usage)
	require.NotNil(t, rows[1].Usage)
	require.NotNil(t, rows[2].Usage)
	require.Equal(t, 0, c2.entries[m2.key].cursor, "cursor must not skip unfinished slot 0")
}
