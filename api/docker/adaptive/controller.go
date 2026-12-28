package adaptive

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/system"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/docker"
	"github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/api/docker/resourcemetrics"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/portainer/portainer/pkg/memorypriority"
	"github.com/rs/zerolog/log"
)

var errUnverifiedLimits = errors.New("Docker allocation verification failed")

var errAwaitingDeployment = errors.New("waiting for an unmetered deployment to finish and a new host sample")

var ErrConflict = errors.New("resource policy conflict")

type engine interface {
	runtimepolicy.Client
	ContainerStatsOneShot(context.Context, string) (container.StatsResponseReader, error)
	ContainerInspect(context.Context, string) (container.InspectResponse, error)
	ContainerUpdate(context.Context, string, container.UpdateConfig) (container.UpdateResponse, error)
	Close() error
}

type checkpoint struct {
	Name              string
	Original, Applied Limits
	// For an originally unlimited CPU, remember the finite protection
	// ceiling (nanocores) separately from any temporary throttle.
	ProtectedCPU int64
	// CPUOnly records independent edits observed during an interrupted
	// adjustment or a partial rollback. Never overwrite them on a retry.
	CPUOnly bool
	// Pending is durable across a crash between Docker update and read-back.
	Pending *Limits
	At      time.Time
}

func (cp checkpoint) recoveryCPU() int64 {
	if original := cpuLimit(cp.Original); original > 0 {
		return original
	}
	return cp.ProtectedCPU
}

type saved struct {
	MemoryState        memoryJournal                     `json:",omitempty"`
	RollbackPending    bool                              `json:",omitempty"`
	Recoveries         map[string]runtimepolicy.Recovery `json:",omitempty"`
	PreviouslyEnforced bool
	Owner              portainer.EndpointID
	Revision           int64
	Policy             runtimepolicy.AdaptivePolicy
	History            []Event
	Changes            map[string]checkpoint
}

type host struct {
	capacity     capacitySample
	protection   MemoryStatus
	healthySince time.Time
	managed      map[string]managedCheck // verified limits for this daemon and policy revision
	heldIDs      map[string]bool         // bounded, immutable allocation labels awaiting cleanup
	heldMiB      int64
	mu           sync.Mutex
	saved
	lastFinished  time.Time
	cursor        int
	streaks       [4]int
	sourceAt      time.Time
	enforcedSince time.Time // recovery and admission require a sample under the current policy
	retries       map[string]retryState
	needsSave     bool
	oom           *uint64
	sample        Sample
	workloads     []Workload
	message       string
}

type Reader func(context.Context, *portainer.Endpoint, system.Info) (resourcemetrics.Usage, error)
type Controller struct {
	settings   func() (*portainer.Settings, error)
	syncMemory func(context.Context, *portainer.Endpoint, string, int64, memorypriority.Policy) error
	handoff    func(portainer.EndpointID, string, string) error
	hosts      sync.Map // Docker daemon ID -> *host. Never hold a global lock over I/O.
	open       func(*portainer.Endpoint) (engine, error)
	endpoint   func(portainer.EndpointID) (*portainer.Endpoint, error)
	read       Reader
	memory     MemoryReader
	save       func(string, saved) error
	limits     func(*portainer.Endpoint) (portainer.RuntimeResourcePolicy, error)
	collector  func(portainer.EndpointID, string) (string, error)
	wake       chan struct{}
}

const stateKey = "docker-resource-policies-v1"

func New(store dataservices.DataStore, factory *client.ClientFactory, read Reader, memory ...MemoryReader) (*Controller, error) {
	c := &Controller{read: read, wake: make(chan struct{}, 1)}
	if len(memory) > 0 {
		c.memory = memory[0]
	}
	c.settings = func() (*portainer.Settings, error) { return store.Settings().Settings() }
	c.endpoint = store.Endpoint().Endpoint
	c.syncMemory = factory.SyncMemoryPriority
	c.handoff = func(ep portainer.EndpointID, oldID, newID string) error {
		return docker.TransferRecreatedContainer(store.Connection(), ep, oldID, newID)
	}
	c.open = func(ep *portainer.Endpoint) (engine, error) {
		timeout := 10 * time.Second
		return factory.CreateClient(ep, "", &timeout)
	}
	c.limits = func(ep *portainer.Endpoint) (portainer.RuntimeResourcePolicy, error) {
		return docker.RuntimePolicy(store, ep)
	}
	c.collector = func(id portainer.EndpointID, daemon string) (string, error) {
		var containerID string
		err := store.Connection().ViewTx(func(tx portainer.Transaction) error {
			var owner portainer.EndpointID
			err := tx.GetObject(portainer.LogExportBucket, portainer.LogCollectorHostKey(daemon), &owner)
			if dataservices.IsErrObjectNotFound(err) {
				owner = id
			} else if err != nil {
				return err
			}
			var reg struct{ ContainerID, HostID string }
			err = tx.GetObject(portainer.LogExportBucket, portainer.LogCollectorKey(owner), &reg)
			if dataservices.IsErrObjectNotFound(err) {
				return nil
			}
			if err != nil {
				return err
			}
			if reg.ContainerID != "" && reg.HostID != daemon {
				return errors.New("collector host identity mismatch")
			}
			containerID = reg.ContainerID
			return nil
		})
		return containerID, err
	}
	c.save = func(id string, v saved) error {
		return store.Connection().UpdateTx(func(tx portainer.Transaction) error {
			states := map[string]saved{}
			err := tx.GetObject("settings", []byte(stateKey), &states)
			if err != nil && !dataservices.IsErrObjectNotFound(err) {
				return err
			}
			states[id] = v
			return tx.UpdateObject("settings", []byte(stateKey), &states)
		})
	}
	states, err := load(store)
	if err != nil {
		return nil, err
	}
	for id, v := range states {
		v.MemoryState.publish(id)
		if v.Changes == nil {
			v.Changes = map[string]checkpoint{}
		}
		h := &host{saved: v}
		h.protection.Incident = v.MemoryState.Incident
		if enforcing(v.Policy) {
			// A cached Agent observation can predate the server restart.
			h.enforcedSince = time.Now()
		}
		c.hosts.Store(id, h)
		if v.PreviouslyEnforced || enforcing(v.Policy) {
			runtimepolicy.RememberManagedHost(id)
		}
		runtimepolicy.SetGate(id, v.Policy, time.Time{}, "unavailable", 0)
	}
	return c, nil
}

func load(store dataservices.DataStore) (map[string]saved, error) {
	states := map[string]saved{}
	err := store.Connection().GetObject("settings", []byte(stateKey), &states)
	if err != nil && !dataservices.IsErrObjectNotFound(err) {
		return nil, err
	}
	for _, v := range states {
		if err := v.Policy.Validate(); err != nil {
			return nil, fmt.Errorf("stored Docker resource policy: %w", err)
		}
	}
	return states, nil
}

// PrimeGates runs before background Git jobs are registered. An enforcing
// policy cannot admit deployments until the new server has sampled the host.
func PrimeGates(store dataservices.DataStore) error {
	states, err := load(store)
	if err != nil {
		return err
	}
	for id, v := range states {
		v.MemoryState.publish(id)
		if v.PreviouslyEnforced || enforcing(v.Policy) {
			runtimepolicy.RememberManagedHost(id)
		}
		runtimepolicy.SetGate(id, v.Policy, time.Time{}, "unavailable", 0)
	}
	return nil
}

func (c *Controller) Run(ctx context.Context) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	slots := make(chan struct{}, 4)
	for {
		now := time.Now()
		c.hosts.Range(func(key, value any) bool {
			h := value.(*host)
			if !h.mu.TryLock() {
				return true
			}
			// Use the current interval even if it changed since the previous
			// sample. Policy edits do not restart the cooldown or skip it.
			if h.Policy.Mode == "inherit" || now.Before(h.lastFinished.Add(time.Duration(h.Policy.IntervalSeconds)*time.Second)) {
				h.mu.Unlock()
				return true
			}
			select {
			case slots <- struct{}{}:
				go func() {
					defer func() { <-slots; h.mu.Unlock() }()
					child, cancel := context.WithTimeout(ctx, 18*time.Second)
					defer cancel()
					c.tick(child, key.(string), h)
					h.lastFinished = time.Now()
				}()
			default:
				h.mu.Unlock()
			}
			return true
		})
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-c.wake:
		}
	}
}

func (h *host) event(name, action, message string) {
	if len(h.History) > 0 && h.History[0].Name == name && h.History[0].Action == action && h.History[0].Message == message {
		return
	}
	h.History = append([]Event{{At: time.Now().UTC(), Name: name, Action: action, Message: message}}, h.History[:min(63, len(h.History))]...)
}

func clonePolicy(p runtimepolicy.AdaptivePolicy) runtimepolicy.AdaptivePolicy {
	p.Rules = append([]runtimepolicy.Rule{}, p.Rules...)
	if p.MemoryProtection != nil {
		m := *p.MemoryProtection
		m.KeepOrder = append([]memorypriority.Rule{}, m.KeepOrder...)
		p.MemoryProtection = &m
	}
	return p
}

func (h *host) status(info system.Info) Status {
	reason := unsupported(info)
	p := clonePolicy(h.Policy)
	msg := h.message
	recoveries := h.recoveryStatus(info.ID)
	if len(recoveries) > 0 && !strings.Contains(msg, errRecovery.Error()) {
		r := recoveries[0]
		msg = fmt.Sprintf("%s for %s. %s. %s", errRecovery, r.Name, r.Reason, msg)
	}
	if reason != "" {
		msg = reason + " " + msg
	}
	return Status{MemoryProtection: h.memoryStatus(), Recoveries: recoveries, RollbackPending: h.RollbackPending && len(h.Changes) > 0, Policy: p, Revision: h.Revision, OwnerID: int(h.Owner), Supported: reason == "", Message: msg, Sample: h.sample,
		Workloads: append([]Workload{}, h.workloads...), History: append([]Event{}, h.History...), CanRollback: len(h.Changes) != 0}
}

func enforcing(p runtimepolicy.AdaptivePolicy) bool { return p.Mode == "hybrid" || p.Mode == "static" }

// Request resolves aliases to the daemon before reading a policy. Only the
// background sampler changes running containers, except for explicit rollback.
func (c *Controller) Request(ctx context.Context, ep *portainer.Endpoint, change *Change, rollback bool) (status Status, resultErr error) {
	if !runtimepolicy.Eligible(ep) {
		return Status{}, ErrConflict
	}
	cli, err := c.open(ep)
	if err != nil {
		return Status{}, err
	}
	defer cli.Close()
	info, err := cli.Info(ctx)
	if err != nil {
		return Status{}, err
	}
	if info.ID == "" || info.OSType != "linux" || (info.Swarm.LocalNodeState != "" && info.Swarm.LocalNodeState != "inactive") {
		return Status{}, fmt.Errorf("%w: select a standalone Linux Docker host", ErrConflict)
	}
	entry, _ := c.hosts.LoadOrStore(info.ID, &host{saved: saved{Policy: runtimepolicy.DefaultAdaptivePolicy(), Changes: map[string]checkpoint{}}})
	h := entry.(*host)
	h.mu.Lock()
	defer h.mu.Unlock()
	// A settings outage must not prevent emergency rollback to Observe Only.
	settings := &portainer.Settings{}
	if c.settings != nil {
		settings, err = c.settings()
		if dataservices.IsErrObjectNotFound(err) {
			settings = &portainer.Settings{}
		} else if err != nil {
			settings = nil
		}
	}
	defer func() {
		if resultErr == nil && settings != nil {
			status.Effective = h.effective(info, settings)
		}
	}()
	if change == nil {
		return h.status(info), nil
	}
	if change.Revision != h.Revision {
		return Status{}, fmt.Errorf("%w: reload the latest policy before saving", ErrConflict)
	}
	p := clonePolicy(change.Policy)
	if change.PreserveOverrides {
		p.Overrides = h.Policy.Overrides
	}
	if rollback {
		p = h.Policy
		p.Mode = "observe"
		if p.MemoryProtection != nil {
			m := *p.MemoryProtection
			m.Mode = "observe"
			p.MemoryProtection = &m
		}
	}
	if change.ReleaseID != "" {
		return c.releaseMemory(ctx, cli, h, info, change.ReleaseID)
	}
	if m := p.MemoryProtection; m != nil && p.Mode != "inherit" {
		if err := m.ValidateHost(info.MemTotal >> 20); err != nil {
			return Status{}, fmt.Errorf("%w: %s", ErrConflict, err)
		}
	}
	if err := p.Validate(); err != nil {
		return Status{}, err
	}
	if p.Overrides != h.Policy.Overrides {
		if settings == nil {
			return Status{}, fmt.Errorf("%w: cannot verify global limits", ErrConflict)
		}
		if err := p.Overrides.Conflict(h.Policy.Overrides, settings); err != nil {
			return Status{}, fmt.Errorf("%w: %s", ErrConflict, err)
		}
	}
	if enforcing(p) {
		if reason := unsupported(info); reason != "" {
			return Status{}, fmt.Errorf("%w: %s", ErrConflict, reason)
		}
		if (int64(p.MinAvailableMiB) << 20) >= info.MemTotal {
			return Status{}, fmt.Errorf("%w: minimum available RAM must be below host capacity", ErrConflict)
		}
		// An unverified host feed would keep the deployment gate closed indefinitely.
		if h.sample.Pressure == "" || h.sample.Pressure == "unavailable" || h.Owner != ep.ID || time.Since(h.sample.At) > time.Duration(h.Policy.IntervalSeconds+45)*time.Second {
			return Status{}, fmt.Errorf("%w: save Observe Only and wait for fresh host metrics on this environment first", ErrConflict)
		}
	}
	release, err := runtimepolicy.LockHost(ctx, info.ID)
	if err != nil {
		return Status{}, err
	}
	defer release()
	// Do not invalidate an admitted replacement between its final
	// verification and Docker Start. Emergency Observe Only is always allowed.
	if enforcing(p) && h.startingReplacement(info.ID) {
		return Status{}, fmt.Errorf("%w: Recreate in progress. Retry saving after the operation finishes", ErrConflict)
	}
	old := h.saved
	if err := c.bindMemory(ctx, cli, ep, h, p, change.MemoryInventoryToken, info.ID); err != nil {
		return Status{}, fmt.Errorf("%w: %s", ErrConflict, err)
	}
	h.PreviouslyEnforced = h.PreviouslyEnforced || enforcing(p) || enforcing(h.Policy)
	h.RollbackPending = rollback && len(h.Changes) > 0
	if p.MemoryProtection == nil || p.MemoryProtection.Mode != "enforce" {
		h.MemoryState.Incident = false
	}
	h.Policy = p
	h.Owner = ep.ID
	h.Revision++
	h.event("Host", "policy", "Mode set to "+p.Mode)
	if err := c.save(info.ID, h.saved); err != nil {
		h.saved = old
		return Status{}, err
	}
	policyAudit(ctx, info.ID, old, h.saved)
	h.protection = MemoryStatus{Sync: "disabled", Inventory: h.protection.Inventory, InventoryToken: h.protection.InventoryToken, Incident: h.MemoryState.Incident}
	h.healthySince = time.Time{}
	if p.MemoryProtection != nil && p.Mode != "inherit" {
		h.protection.Sync = "pending"
	}
	// The Agent never initiates a stop. Revoke its preview on explicit disable.
	if (p.MemoryProtection == nil || p.Mode == "inherit") && old.Policy.MemoryProtection != nil && ep.Type == portainer.AgentOnDockerEnvironment && c.syncMemory != nil {
		if err := c.syncMemory(ctx, ep, info.ID, h.Revision, memorypriority.Policy{Mode: "disabled"}); err != nil {
			h.protection.Sync = "disconnected"
			h.protection.Message = "Disabled locally. Agent revocation could not be confirmed."
		}
	}
	h.streaks = [4]int{}
	// A rollback retry on the same daemon and endpoint must continue
	// the bounded scan, or large hosts could never restore CPU limits.
	if !rollback || old.Owner != ep.ID {
		h.managed = nil
		h.cursor = 0
	}
	h.workloads = nil
	h.heldIDs, h.heldMiB = nil, 0
	h.message = ""
	if p.Mode == "inherit" || old.Owner != ep.ID {
		h.sourceAt = time.Time{}
		h.sample = Sample{}
		h.oom = nil
		h.lastFinished = time.Time{}
	}
	if !rollback {
		// Keep the previous reading for display, but never increase CPU
		// from a pressure band calculated under earlier thresholds.
		h.enforcedSince = time.Now()
	}
	if enforcing(p) {
		runtimepolicy.RememberManagedHost(info.ID)
		h.message = "Waiting for the next sample. New admissions are held."
	}
	runtimepolicy.SetGate(info.ID, p, time.Time{}, "unavailable", 0)
	if rollback {
		if err := c.restore(ctx, ep, info, h, cli); err != nil {
			h.message = "Observe Only is active. Rollback could not finish. Review pending workloads and retry."
			h.event("Host", "rollback pending", h.message)
			log.Warn().Err(err).Int("endpoint", int(ep.ID)).Msg("Docker resource rollback incomplete")
			if saveErr := c.save(info.ID, h.saved); saveErr != nil {
				return Status{}, saveErr
			}
		}
	}
	select {
	case c.wake <- struct{}{}:
	default:
	}
	return h.status(info), nil
}

func (c *Controller) tick(ctx context.Context, id string, h *host) {
	original := h.saved
	original.Changes = maps.Clone(h.Changes)
	original.Recoveries = maps.Clone(h.Recoveries)
	previousPressure := h.sample.Pressure
	err := c.sample(ctx, id, h)
	if errors.Is(err, errHostBusy) {
		h.healthySince = time.Time{}
		// Contention is not a failed measurement. Existing samples expire
		// normally. Do not manufacture a newer timestamp or a pressure band.
		h.message = "Host operation in progress. Keeping the last measurement until it expires."
		return
	}
	if err != nil {
		h.heldIDs, h.heldMiB = nil, 0
		h.healthySince = time.Time{}
		if h.Policy.MemoryProtection != nil {
			h.protection.NextID = ""
			h.protection.Sync = "disconnected"
			h.protection.Message = "Cannot verify a fresh host sample. Stops are paused."
		}
		// A failed Docker write check invalidates capacity, not the
		// freshly measured host pressure. Report them separately.
		if !errors.Is(err, errUnverifiedLimits) {
			h.sample = Sample{Pressure: "unavailable"}
		}
		h.streaks = [4]int{}
		h.workloads = nil
		h.message = "Host data unavailable. Automatic updates are paused."
		if errors.Is(err, errRecovery) || errors.Is(err, errUnverifiedLimits) {
			h.message = err.Error() + ". Automatic updates are paused."
		}
		if errors.Is(err, errAwaitingDeployment) {
			h.message = "Waiting for deployments started in Observe Only to finish and a fresh RAM sample."
		}
		if enforcing(h.Policy) {
			h.message += " New admissions are held."
		}
		h.event("Host", "paused", h.message)
		runtimepolicy.SetGate(id, h.Policy, time.Time{}, "unavailable", 0)
		log.Debug().Err(err).Int("endpoint", int(h.Owner)).Msg("Docker resource sample unavailable")
	}
	h.auditPressure(id, previousPressure)
	if h.needsSave || original.MemoryState.Incident != h.MemoryState.Incident || !maps.Equal(h.Recoveries, original.Recoveries) || !slices.Equal(original.History, h.History) || !maps.Equal(original.Changes, h.Changes) {
		err := c.save(id, h.saved)
		h.needsSave = err != nil
		if err != nil {
			runtimepolicy.SetGate(id, h.Policy, time.Time{}, "unavailable", 0)
			h.message = "Cannot persist resource history. Check Portainer storage."
			log.Error().Err(err).Msg("Docker resource history write failed")
		}
	}
}
