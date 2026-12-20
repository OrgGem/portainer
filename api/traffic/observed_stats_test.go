package traffic

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/stretchr/testify/require"
)

func statsFrame(stream byte, payload string) []byte {
	h := make([]byte, 8)
	h[0] = stream
	binary.BigEndian.PutUint32(h[4:], uint32(len(payload)))
	return append(h, payload...)
}

func statsEvent(at int64, backend, label, method string, code, duration int) string {
	return fmt.Sprintf("%s "+`{"client_ip":"192.0.2.1","method":%q,"path":"/private","status":%d,"bytes":125,"duration_ms":%d,"target":%q,"backend":%q}`+"\n",
		time.Unix(at, 123).UTC().Format(time.RFC3339Nano), method, code, duration, label, backend)
}

func TestObservedStatsComposeWindow(t *testing.T) {
	r := exampleRoute()
	r.AccessLog, r.Canary = true, "7/111/green"
	rev := Revision{Number: 3, Routes: []Route{r}}
	id := backend(r)
	sample := newObserved(rev)
	sample.From, sample.SampledAt = 500, 600
	lines := statsEvent(499, id, r.Source, "GET", 200, 2) +
		statsEvent(500, id, r.Source, "GET", 201, 4) +
		statsEvent(510, id, r.Source, "GET", 302, 0) +
		statsEvent(599, id+"_next", r.Canary, "POST", 503, 8) +
		statsEvent(530, id, r.Source, "GET", 403, -1) +
		statsEvent(600, id, r.Source, "GET", 200, 200)
	lines = strings.ReplaceAll(lines, r.Source, `7\/111\/web`)
	stream := append(statsFrame(1, lines[:112]), statsFrame(2, lines)...)
	stream = append(stream, statsFrame(1, lines[112:])...)
	require.NoError(t, aggregateObserved(&sample, rev, iotest.OneByteReader(bytes.NewReader(stream))))
	require.False(t, sample.Truncated)
	require.Zero(t, sample.Skipped)
	require.Equal(t, []ObservedRoute{{ID: id, Enabled: true, CanaryCount: 1, FlowStats: FlowStats{
		Count: 4, Bytes: 500, DurationCount: 3, AverageMs: 4, P95Ms: 8, Http2xx: 1, Http3xx: 1, Http4xx: 1, Http5xx: 1, LastSeen: 599,
	}}}, sample.Routes)
	raw, err := json.Marshal(sample)
	require.NoError(t, err)
	for _, private := range []string{"192.0.2.1", "GET", "/private", "green", "web", "demo.test", "client_ip", "path", "target", "method"} {
		require.NotContains(t, string(raw), private)
	}
}

func TestObservedStatsProxyPoolsAndTCP(t *testing.T) {
	for _, kind := range []string{ProxyKindHTTPShared, ProxyKindHTTPDedicated, ProxyKindTLSSNI, ProxyKindTCPDedicated} {
		t.Run(kind, func(t *testing.T) {
			p := ProxyRoute{Kind: kind, ID: "east", AccessLog: true, Targets: []ProxyTarget{
				{Address: "2001:db8::3", Port: 8080}, {Address: "other.example", Port: 8081},
			}}
			rev := Revision{Proxies: []ProxyRoute{p}}
			id := proxyBackend(p)
			tcp := kind == ProxyKindTCPDedicated || kind == ProxyKindTLSSNI
			method, status := "GET", 200
			if tcp {
				method, status = "TCP", 0
			}
			const target = "[2001:db8::3]:8080"
			lines := statsEvent(42, id, "other.example:8081", method, status, 20) +
				statsEvent(42, id, target, "TCP", 200, 20) +
				statsEvent(42, id, target, "GET", 0, 20) +
				statsEvent(42, id, target, method, status, 97)
			sample := Observed{From: 1, SampledAt: 51}
			require.NoError(t, aggregateObserved(&sample, rev, bytes.NewReader(statsFrame(1, lines))))
			require.Equal(t, 3, sample.Skipped)
			flow := FlowStats{Count: 1, Bytes: 125, DurationCount: 1, AverageMs: 97, P95Ms: 97, LastSeen: 42}
			if !tcp {
				flow.Http2xx = 1
			}
			require.Equal(t, []ObservedRoute{{ID: id, Enabled: true, TCP: tcp, FlowStats: flow}}, sample.Routes)
			raw, err := json.Marshal(sample)
			require.NoError(t, err)
			require.NotContains(t, string(raw), "db8")
			require.NotContains(t, string(raw), "other.example")
		})
	}
}

func TestObservedStatsIgnoresInvalidAndStaleEntries(t *testing.T) {
	on, off, hidden := exampleRoute(), exampleRoute(), exampleRoute()
	on.AccessLog = true
	off.Path = "/off"
	hidden.AccessLog, hidden.Disabled, hidden.Path = true, true, "/deleted"
	rev := Revision{Routes: []Route{on, off, hidden}}
	line := statsEvent(35, backend(on), on.Source, "POST", 200, 35)
	skipped := []string{
		"no date\n", "bad-date bad-body\n", strings.Repeat("x", observedLine+1) + "\n",
		strings.Replace(line, `"bytes":125`, `"bytes":-1`, 1),
		strings.Replace(line, `"bytes":125`, `"bytes":9007199254740991`, 1),
		strings.Replace(line, `"status":200`, `"status":null`, 1),
		strings.Replace(line, `"duration_ms":35`, `"other":35`, 1),
		strings.Replace(line, `"bytes":125`, `"bytes":`, 1),
		statsEvent(35, backend(on), on.Source, "GET", 600, 1),
		statsEvent(35, backend(on), on.Source, "GET", 202, -2),
		statsEvent(35, backend(on), "7/110/web", "GET", 202, 1),
		statsEvent(35, backend(on)+"_next", on.Source, "GET", 202, 1),
		statsEvent(35, backend(off), off.Source, "GET", 202, 1),
		statsEvent(35, backend(hidden), hidden.Source, "GET", 202, 1),
	}
	sample := Observed{From: 1, SampledAt: 100}
	stream := statsFrame(1, line+strings.Join(skipped, "")+"\n"+line)
	require.NoError(t, aggregateObserved(&sample, rev, bytes.NewReader(stream)))
	require.Equal(t, len(skipped), sample.Skipped)
	require.False(t, sample.Truncated)
	require.Len(t, sample.Routes, 2)
	require.Equal(t, 2, sample.Routes[0].Count)
	require.False(t, sample.Routes[1].Enabled)
	require.Zero(t, sample.Routes[1].Count)
	require.Error(t, aggregateObserved(&sample, Revision{Routes: []Route{on, on}}, bytes.NewReader(stream)))
}

func TestObservedStatsTailAndPercentile(t *testing.T) {
	r := exampleRoute()
	r.AccessLog = true
	rev := Revision{Routes: []Route{r}}
	var events strings.Builder
	for i := 1; i <= observedLimit; i++ {
		events.WriteString(statsEvent(3, backend(r), r.Source, "GET", 200, i))
	}
	for _, prefix := range []string{"", "extra\n", "other\nextra\n"} {
		sample := Observed{From: 1, SampledAt: 100}
		require.NoError(t, aggregateObserved(&sample, rev, bytes.NewReader(statsFrame(1, prefix+events.String()))))
		require.Equal(t, prefix != "", sample.Truncated)
		require.Zero(t, sample.Skipped)
		require.Equal(t, observedLimit, sample.Routes[0].Count)
		require.Equal(t, 4750, sample.Routes[0].P95Ms)
		require.Equal(t, 2500.5, sample.Routes[0].AverageMs)
	}
}

func TestObservedStatsBoundsAndStreamErrors(t *testing.T) {
	r := exampleRoute()
	r.AccessLog = true
	rev := Revision{Routes: []Route{r}}
	line := statsEvent(3, backend(r), r.Source, "GET", 200, 3)
	sample := Observed{From: 1, SampledAt: 100}
	frame := statsFrame(1, line)
	huge := append(frame, statsFrame(1, strings.Repeat("x", observedBytes+500))...)
	reader := bytes.NewReader(huge)
	require.NoError(t, aggregateObserved(&sample, rev, reader))
	require.True(t, sample.Truncated)
	require.Equal(t, 1, sample.Routes[0].Count)
	require.Equal(t, len(huge)-observedBytes-1, reader.Len())
	for _, broken := range [][]byte{
		{1, 0, 0}, {1, 0, 0, 0, 0xff, 0xff, 0xff, 0xff},
		statsFrame(3, "private error"), frame[:len(frame)-2],
	} {
		var empty Observed
		err := aggregateObserved(&empty, rev, bytes.NewReader(broken))
		require.ErrorIs(t, err, errObservedStream)
		require.NotContains(t, err.Error(), "private")
		require.Empty(t, empty.Routes)
	}
	err := aggregateObserved(&sample, rev, iotest.ErrReader(errors.New("private error")))
	require.ErrorIs(t, err, errObservedStream)
	require.NotContains(t, err.Error(), "private")
}
