//go:build !linux

package resourcemetrics

import (
	"context"
	"errors"
)

func HostFilesystem(root, source string) *Metric { return nil }
func HostFilesystems(ctx context.Context, root string, sources []string) []*Metric {
	return make([]*Metric, len(sources))
}
func Host(ctx context.Context, root string, info Info) Usage {
	return Usage{CPU: Unknown("cores", "unavailable"), Memory: Unknown("bytes", "unavailable"), Mounts: []Mount{}, Notes: []string{"Host metrics collector requires Linux"}}
}

func HostMemory(string) (MemorySnapshot, error) {
	return MemorySnapshot{}, errors.New("requires Linux host metrics")
}
