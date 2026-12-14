package logexport

import (
	"errors"
	"fmt"
	"io"
	"strings"

	portainer "github.com/portainer/portainer/api"
	"github.com/segmentio/encoding/json"
)

// QueuePolicy is per activation, shared by its replicas. Loss on overflow
// must be explicitly selected. Disk queues live on Vector's data volume.
type QueuePolicy struct {
	DiskMiB  int
	WhenFull string
}

type CollectorStorage struct {
	HostWorker    bool
	Host          *QueuePolicy `json:",omitempty"`
	S3            *QueuePolicy `json:",omitempty"`
	Elasticsearch *QueuePolicy `json:",omitempty"`
	Loki          *QueuePolicy `json:",omitempty"`
}

type storageEntry struct {
	EnvironmentID portainer.EndpointID
	HostID        string
	CollectorStorage
}

func (q *QueuePolicy) valid() bool {
	return q == nil || (q.WhenFull == "block" || q.WhenFull == "drop_newest") &&
		(q.DiskMiB == 0 || q.DiskMiB >= 300 && q.DiskMiB <= 4096)
}

func (s CollectorStorage) valid() bool {
	return s.Elasticsearch.valid() && s.Host.valid() && s.Loki.valid() && s.S3.valid() &&
		(!s.HostWorker || s.Host != nil && s.Host.DiskMiB > 0)
}

// StorageForInstall pins the policy at first registration. Changing a server
// environment variable must not silently switch a running writer or queue.
func StorageForInstall(raw string, env portainer.EndpointID, host string) (*CollectorStorage, error) {
	if raw == "" {
		return nil, nil
	}
	var entries []storageEntry
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if len(raw) > 65536 || decoder.Decode(&entries) != nil || entries == nil || len(entries) > 128 || !errors.Is(decoder.Decode(new(any)), io.EOF) {
		return nil, ErrInvalid
	}
	seen := map[portainer.EndpointID]bool{}
	hosts := map[string]bool{}
	var policy *CollectorStorage
	for i := range entries {
		e := &entries[i]
		if e.EnvironmentID < 1 || e.HostID == "" || seen[e.EnvironmentID] || hosts[e.HostID] || !e.valid() {
			return nil, ErrInvalid
		}
		seen[e.EnvironmentID], hosts[e.HostID] = true, true
		if e.EnvironmentID == env || e.HostID == host {
			if e.EnvironmentID != env || e.HostID != host {
				return nil, ErrConflict
			}
			policy = &e.CollectorStorage
		}
	}
	return policy, nil
}

const WorkerAddress = "127.0.0.1:18686"

func (r CollectorRoute) configureStorage(sink map[string]any, ext string) error {
	s := r.Storage
	if s == nil {
		return nil
	}
	if !s.valid() {
		return ErrInvalid
	}
	q := s.Host
	switch {
	case r.Elastic != nil:
		q = s.Elasticsearch
	case r.Loki != nil:
		q = s.Loki
	case r.S3 != nil:
		q = s.S3
	case s.HostWorker:
		if !strings.HasPrefix(r.Directory, fmt.Sprintf("env-%d/host-%s/", r.EnvironmentID, r.Rule.Definition.DestinationID)) {
			return ErrInvalid
		}
		clear(sink)
		sink["type"] = "http"
		sink["uri"] = "http://" + WorkerAddress + "/write/{{ relative }}/%Y/%m/%d/%H." + ext
		sink["method"] = "post"
		sink["encoding"] = map[string]string{"codec": "text"}
		sink["framing"] = map[string]string{"method": "newline_delimited"}
		sink["compression"] = "none"
		sink["batch"] = map[string]int{"max_events": 1}
		sink["request"] = map[string]int{"concurrency": 1, "timeout_secs": 10}
		sink["healthcheck"] = map[string]bool{"enabled": false}
	}
	if q != nil {
		buffer := map[string]any{"type": "memory", "max_events": ArchiveQueueEvents, "when_full": q.WhenFull}
		if q.DiskMiB > 0 {
			buffer = map[string]any{"type": "disk", "max_size": int64(q.DiskMiB) << 20, "when_full": q.WhenFull}
		}
		sink["buffer"] = buffer
	}
	return nil
}
