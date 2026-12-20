package traffic

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"slices"
	"strconv"
	"time"

	portainer "github.com/portainer/portainer/api"
)

const (
	observedLimit = 5000
	observedBytes = 4 << 20
	observedLine  = 32 << 10
)

// Observed contains only per-route counters and coverage, never log records.
// From and SampledAt bound the half-open interval in Unix seconds.
type Observed struct {
	EndpointID      portainer.EndpointID
	Revision        int
	ContainerID     string
	Window          int
	From, SampledAt int64
	Status          string
	Truncated       bool
	Skipped         int
	Routes          []ObservedRoute
}

type ObservedRoute struct {
	FlowStats
	ID           string
	Enabled, TCP bool
	CanaryCount  int
}

type FlowStats struct {
	Count                              int
	Bytes                              int64
	DurationCount                      int
	AverageMs                          float64
	P95Ms                              int
	Http2xx, Http3xx, Http4xx, Http5xx int
	LastSeen                           int64
}

func newObserved(rev Revision) Observed {
	out := Observed{Revision: rev.Number, Routes: []ObservedRoute{}}
	for _, r := range rev.Routes {
		if !r.Disabled {
			out.Routes = append(out.Routes, ObservedRoute{ID: backend(r), Enabled: r.AccessLog})
		}
	}
	for _, p := range rev.Proxies {
		if !p.Disabled {
			out.Routes = append(out.Routes, ObservedRoute{ID: proxyBackend(p), Enabled: p.AccessLog, TCP: p.Kind == ProxyKindTCPDedicated || p.Kind == ProxyKindTLSSNI})
		}
	}
	return out
}

var errObservedStream = errors.New("invalid HAProxy observation stream")

// Docker multiplexes non-TTY logs. Bound the wire bytes independently of Tail
// and never allocate from a frame's length. Compact stdout frames in place so
// that split lines can be decoded without treating stderr as access traffic.
func observedStdout(logs io.Reader) ([]byte, bool, error) {
	wire, err := io.ReadAll(io.LimitReader(logs, observedBytes+1))
	if err != nil {
		return nil, false, errObservedStream
	}
	truncated := len(wire) > observedBytes
	if truncated {
		wire = wire[:observedBytes]
	}
	data := wire[:0]
	for len(wire) > 0 {
		if len(wire) < 8 {
			if truncated {
				break
			}
			return nil, false, errObservedStream
		}
		stream := wire[0]
		size := binary.BigEndian.Uint32(wire[4:8])
		if (stream != 1 && stream != 2) || wire[1] != 0 || wire[2] != 0 || wire[3] != 0 {
			return nil, false, errObservedStream
		}
		wire = wire[8:]
		if uint64(size) > uint64(len(wire)) {
			if truncated {
				break
			}
			return nil, false, errObservedStream
		}
		if stream == 1 {
			data = append(data, wire[:size]...)
		}
		wire = wire[size:]
	}
	if truncated {
		data = data[:bytes.LastIndexByte(data, '\n')+1]
	}
	return data, truncated, nil
}

type observedTarget struct {
	row    int
	label  string
	canary bool
}

// The proxy log target is a static label from renderProxyBackend. In a pool
// it does not identify the server that processed a request.
func observedTargets(rev Revision, rows []ObservedRoute) (map[string]observedTarget, error) {
	index := make(map[string]int)
	for i, row := range rows {
		if _, duplicate := index[row.ID]; duplicate {
			return nil, errObservedStream
		}
		index[row.ID] = i
	}
	targets := make(map[string]observedTarget)
	for _, r := range rev.Routes {
		if r.Disabled || !r.AccessLog {
			continue
		}
		id := backend(r)
		targets[id] = observedTarget{row: index[id], label: r.Source}
		if r.Canary != "" {
			targets[id+"_next"] = observedTarget{row: index[id], label: r.Canary, canary: true}
		}
	}
	for _, p := range rev.Proxies {
		if p.Disabled || !p.AccessLog {
			continue
		}
		if len(p.Targets) == 0 {
			return nil, errObservedStream
		}
		id := proxyBackend(p)
		first := p.Targets[0]
		targets[id] = observedTarget{row: index[id], label: net.JoinHostPort(canonicalTargetAddress(first.Address), strconv.Itoa(first.Port))}
	}
	return targets, nil
}

type accessSample struct {
	Backend  string `json:"backend"`
	Target   string `json:"target"`
	Method   string `json:"method"`
	Status   *int   `json:"status"`
	Bytes    *int64 `json:"bytes"`
	Duration *int   `json:"duration_ms"`
}

func (s accessSample) valid(tcp bool) bool {
	if s.Status == nil || s.Duration == nil || *s.Duration < -1 || *s.Duration > 1<<31-1 || s.Bytes == nil || *s.Bytes < 0 {
		return false
	}
	if tcp {
		return s.Method == "TCP" && *s.Status == 0
	}
	return s.Method != "" && s.Method != "TCP" && *s.Status >= 100 && *s.Status < 600
}

func aggregateObserved(out *Observed, rev Revision, logs io.Reader) error {
	rows := newObserved(rev).Routes
	targets, err := observedTargets(rev, rows)
	if err != nil {
		return err
	}
	data, truncated, err := observedStdout(logs)
	if err != nil {
		return err
	}
	// A Tail of limit+1 detects truncation. Keep the latest records, including
	// when a log driver returns more lines than requested.
	data = bytes.TrimSuffix(data, []byte("\n"))
	start := len(data)
	for i := 0; i < observedLimit; i++ {
		start = bytes.LastIndexByte(data[:start], '\n')
		if start < 0 {
			break
		}
	}
	if start >= 0 {
		data = data[start+1:]
		truncated = true
	}
	durations := make([][]int, len(rows))
	skipped := 0
	var totalBytes int64
	for line := range bytes.SplitSeq(data, []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		stamp, payload, found := bytes.Cut(line, []byte(" "))
		if !found || len(stamp) > 40 || len(line) > observedLine {
			skipped++
			continue
		}
		ts, err := time.Parse(time.RFC3339Nano, string(stamp))
		if err != nil {
			skipped++
			continue
		}
		if ts.Unix() < out.From || ts.Unix() >= out.SampledAt {
			continue
		}
		var s accessSample
		if json.Unmarshal(payload, &s) != nil {
			skipped++
			continue
		}
		target, ok := targets[s.Backend]
		if !ok || target.label != s.Target || !s.valid(rows[target.row].TCP) || *s.Bytes > 1<<53-1-totalBytes {
			skipped++
			continue
		}
		row := &rows[target.row]
		row.Count++
		row.Bytes += *s.Bytes
		totalBytes += *s.Bytes
		row.LastSeen = max(row.LastSeen, ts.Unix())
		if target.canary {
			row.CanaryCount++
		}
		switch *s.Status / 100 {
		case 2:
			row.Http2xx++
		case 3:
			row.Http3xx++
		case 4:
			row.Http4xx++
		case 5:
			row.Http5xx++
		}
		if *s.Duration >= 0 {
			row.AverageMs += float64(*s.Duration)
			durations[target.row] = append(durations[target.row], *s.Duration)
		}
	}
	for i, d := range durations {
		if len(d) == 0 {
			continue
		}
		slices.Sort(d)
		rows[i].DurationCount = len(d)
		rows[i].AverageMs /= float64(len(d))
		rows[i].P95Ms = d[(len(d)*95-1)/100] // nearest rank
	}
	out.Routes, out.Skipped, out.Truncated = rows, skipped, truncated
	return nil
}
