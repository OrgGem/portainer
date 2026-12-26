package resourcemetrics

import (
	"errors"
	"strconv"
	"strings"
)

// MemorySnapshot is separate from the dashboard's cached CPU and disk scan.
// Byte counts are read together from the Docker host.
type MemorySnapshot struct {
	Total     int64 `json:"total"`
	Available int64 `json:"available"`
}

func parseMemory(data []byte) (MemorySnapshot, error) {
	var m MemorySnapshot
	have := map[string]bool{}
	for line := range strings.SplitSeq(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) == 0 || (f[0] != "MemTotal:" && f[0] != "MemAvailable:") {
			continue
		}
		if have[f[0]] || len(f) != 3 || f[2] != "kB" {
			return m, errors.New("invalid Linux memory counter")
		}
		value, err := strconv.ParseUint(f[1], 10, 53)
		if err != nil {
			return m, errors.New("invalid Linux memory value")
		}
		have[f[0]] = true
		if f[0] == "MemTotal:" {
			m.Total = int64(value) * 1024
		} else {
			m.Available = int64(value) * 1024
		}
	}
	if len(have) != 2 || m.Total <= 0 || m.Available > m.Total {
		return m, errors.New("incomplete host memory counters")
	}
	return m, nil
}
