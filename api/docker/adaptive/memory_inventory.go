package adaptive

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/docker/docker/api/types/container"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/portainer/portainer/pkg/memorypriority"
)

// The inventory is daemon-wide, independent of the rotating planner window.
// Never persist an Inspect response, credentials or unrelated Docker labels.
type MemoryItem struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Stack     string `json:"stack"`
	Service   string `json:"service"`
	State     string `json:"state"`
	Healthy   bool   `json:"healthy"`
	Protected bool   `json:"protected"`
	Reason    string `json:"reason"`
	Collector bool   `json:"collector"`
}
type MemoryStatus struct {
	InventoryToken  string             `json:"inventoryToken"`
	Sync            string             `json:"sync"`
	AppliedRevision int64              `json:"appliedRevision"`
	Message         string             `json:"message"`
	Incident        bool               `json:"incident"`
	NextID          string             `json:"nextId"`
	Inventory       []MemoryItem       `json:"inventory"`
	Quarantines     []QuarantineStatus `json:"quarantines"`
}
type QuarantineStatus struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	Reason        string    `json:"reason"`
	At            time.Time `json:"at"`
	Phase         string    `json:"phase"`
	RestartPolicy string    `json:"restartPolicy"`
}
type memoryBinding struct {
	Name, Stack, Service string
	Collector            bool
}
type quarantined struct {
	QuarantineStatus
	Stack, Service string
	StartedAt      string
}
type memoryJournal struct {
	Incident    bool                     `json:",omitempty"`
	Bindings    map[string]memoryBinding `json:",omitempty"`
	Quarantined map[string]quarantined   `json:",omitempty"`
}

func (j memoryJournal) publish(daemon string) {
	entries := make([]runtimepolicy.Quarantine, 0, len(j.Quarantined))
	for _, q := range j.Quarantined {
		entries = append(entries, runtimepolicy.Quarantine{ID: q.ID, Name: q.Name, Stack: q.Stack, Service: q.Service})
	}
	runtimepolicy.SetQuarantines(daemon, entries)
}

func (h *host) memoryStatus() *MemoryStatus {
	s := h.protection
	if s.Sync == "" {
		s.Sync = "disabled"
		if h.Policy.MemoryProtection != nil && h.Policy.Mode != "inherit" {
			s.Sync = "pending"
		}
	}
	s.Inventory = append([]MemoryItem{}, s.Inventory...)
	s.Quarantines = make([]QuarantineStatus, 0, len(h.MemoryState.Quarantined))
	for _, q := range h.MemoryState.Quarantined {
		s.Quarantines = append(s.Quarantines, q.QuarantineStatus)
	}
	slices.SortFunc(s.Quarantines, func(a, b QuarantineStatus) int { return strings.Compare(a.ID, b.ID) })
	return &s
}

func (v MemoryItem) binding() memoryBinding {
	return memoryBinding{v.Name, v.Stack, v.Service, v.Collector}
}

func memoryInventory(items []container.Summary, collector string) []MemoryItem {
	result := make([]MemoryItem, 0, len(items))
	hostname, _ := os.Hostname()
	for _, item := range items {
		name := ""
		if len(item.Names) > 0 {
			name = strings.TrimPrefix(item.Names[0], "/")
		}
		v := MemoryItem{ID: item.ID, Name: name, Stack: item.Labels["com.docker.compose.project"], Service: item.Labels["com.docker.compose.service"], State: string(item.State), Healthy: item.State == "running" && !strings.Contains(item.Status, "(unhealthy)") && !strings.Contains(item.Status, "health: starting"), Collector: collector != "" && item.ID == collector}
		image := strings.ToLower(item.Image)
		switch {
		case name == "" || item.ID == "":
			v.Reason = "Missing container identity"
		case (len(hostname) >= 12 && strings.HasPrefix(item.ID, hostname)) || strings.Contains(image, "portainer/agent") || strings.Contains(image, "portainer/portainer") || strings.Contains(image, "orggem/portainer") || item.Labels["io.portainer.traffic.owner"] != "" || item.Labels["io.portainer.memory.protected"] == "true":
			v.Reason = "Management or protected workload"
		case strings.EqualFold(item.Labels["com.docker.compose.oneoff"], "true"):
			v.Healthy = false
			v.Reason = "Transient Compose workload"
		case item.Labels["com.docker.swarm.service.id"] != "":
			v.Reason = "Swarm workload"
		case v.Collector: // A registered Vector has its own ID and its own priority.
		case infrastructure(item, collector):
			v.Reason = "Management or infrastructure"
		case (v.Stack == "") != (v.Service == ""):
			v.Reason = "Incomplete Compose identity"
		}
		v.Protected = v.Reason != ""
		result = append(result, v)
	}
	slices.SortFunc(result, func(a, b MemoryItem) int { return strings.Compare(a.ID, b.ID) })
	return result
}

// The token is a concurrency check for the exact sorted inventory displayed
// to the admin. IDs alone do not detect swapped names or a changed service.
func inventoryToken(daemon string, items []MemoryItem) string {
	if len(items) == 0 {
		return ""
	}
	hash := sha256.New()
	encoder := json.NewEncoder(hash)
	if encoder.Encode(daemon) != nil || encoder.Encode(items) != nil {
		return ""
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// Snapshot exact IDs only after an explicit admin save. A replacement is not
// authorized by reusing a name or Compose label. Require a new review.
func (c *Controller) bindMemory(ctx context.Context, cli engine, ep *portainer.Endpoint, h *host, policy runtimepolicy.AdaptivePolicy, reviewed string, daemon string) error {
	m := policy.MemoryProtection
	if m == nil || m.Mode != "enforce" {
		h.MemoryState.Bindings = nil
		return nil
	}
	if c.memory == nil {
		return errors.New("live host memory verification is unavailable")
	}
	collector, err := c.collector(ep.ID, daemon)
	if err != nil {
		return errors.New("cannot verify the registered collector")
	}
	items, err := cli.ContainerList(ctx, container.ListOptions{All: true})
	if err != nil {
		return errors.New("cannot verify memory targets")
	}
	inventory := memoryInventory(items, collector)
	if reviewed == "" || reviewed != h.protection.InventoryToken || reviewed != inventoryToken(daemon, inventory) {
		return errors.New("container inventory changed. Review the current workload identities and try again")
	}
	bindings := map[string]memoryBinding{}
	for _, v := range inventory {
		r, _, ok := m.Match(v.Name, v.Stack, v.Service)
		if !ok || r.Tier == "locked" {
			continue
		}
		if v.Protected || v.Collector && r.Target.Scope != "container" {
			return fmt.Errorf("exclude protected workload %s or lock it explicitly", v.Name)
		}
		bindings[v.ID] = v.binding()
	}
	if len(bindings) == 0 {
		return errors.New("select at least one eligible workload before enabling automatic stops")
	}
	h.MemoryState.Bindings = bindings
	return nil
}

// Apply replica floors of every matching rule, even when an exact-name rule
// would otherwise override the service or stack. Stack floors are per service.
func chooseMemoryTarget(p memorypriority.Policy, items []MemoryItem, available int64, bindings map[string]memoryBinding, quarantine map[string]quarantined) (MemoryItem, string) {
	type group struct{ stack, service string }
	running := map[group]int{}
	for _, v := range items {
		if _, held := quarantine[v.ID]; !held && v.Healthy && v.Service != "" {
			running[group{v.Stack, v.Service}]++
		}
	}
	var best MemoryItem
	rank := -1
	for _, v := range items {
		if v.Protected || v.State != "running" {
			continue
		}
		if _, held := quarantine[v.ID]; held {
			continue
		}
		r, i, ok := p.Match(v.Name, v.Stack, v.Service)
		if !ok || !p.Eligible(r.Tier, available) || v.Collector && r.Target.Scope != "container" {
			continue
		}
		if p.Mode == "enforce" && bindings[v.ID] != v.binding() {
			return MemoryItem{}, "Container identity changed. Review targets and save the policy again."
		}
		skip := false
		for _, rule := range p.KeepOrder {
			if rule.MinRunning == 0 || !rule.Matches(v.Name, v.Stack, v.Service) {
				continue
			}
			if rule.Target.Scope == "container" || running[group{v.Stack, v.Service}] <= rule.MinRunning {
				skip = true
				break
			}
		}
		if !skip && i > rank {
			best, rank = v, i
		}
	}
	if rank < 0 {
		return MemoryItem{}, "No eligible replica. Check protected workloads, thresholds and replica floors."
	}
	return best, "Next to stop: " + best.Name
}
