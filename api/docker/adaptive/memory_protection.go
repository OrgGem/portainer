package adaptive

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/system"
	"github.com/docker/docker/errdefs"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/audit"
	"github.com/portainer/portainer/api/audit/trace"
	"github.com/portainer/portainer/api/docker"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/portainer/portainer/pkg/memorypriority"
)

// Under h.mu and, in Hybrid, the shared daemon lock. A true result holds
// admission for this sample and skips the adaptive planner's Docker writes.
func (c *Controller) protectMemory(ctx context.Context, ep *portainer.Endpoint, cli engine, info system.Info, h *host, s workloadSnapshot, collector string) bool {
	status := &h.protection
	status.Inventory = memoryInventory(s.items, collector)
	status.InventoryToken = inventoryToken(info.ID, status.Inventory)
	status.NextID = ""
	confirmed := c.confirmQuarantines(ctx, cli, info.ID, h, s)
	p := h.Policy.MemoryProtection
	if p == nil {
		return false
	}
	enforce := p.Mode == "enforce" && h.Policy.Mode == "hybrid"
	if err := p.ValidateHost(info.MemTotal >> 20); err != nil {
		status.Sync = "rejected"
		status.Message = err.Error()
		h.healthySince = time.Time{}
		return enforce
	}
	if ep.Type == portainer.AgentOnDockerEnvironment && (c.syncMemory == nil || c.syncMemory(ctx, ep, info.ID, h.Revision, *p) != nil) {
		status.Sync = "rejected"
		status.Message = "Agent did not confirm this policy. Automatic stops are paused."
		h.healthySince = time.Time{}
		return enforce
	}
	status.Sync = "applied"
	status.AppliedRevision = h.Revision
	if !confirmed {
		h.healthySince = time.Time{}
		status.Message = "Verify the quarantined container before continuing."
		return enforce
	}
	ram := h.sample.AvailableMiB
	if ram > p.ThresholdsMiB.Standard {
		status.Message = "Above the stop threshold."
		if !status.Incident {
			return false
		}
		if ram <= p.ThresholdsMiB.RecoverAbove {
			h.healthySince = time.Time{}
		} else if h.healthySince.IsZero() {
			h.healthySince = h.sample.At
		}
		if !h.healthySince.IsZero() && h.sample.At.Sub(h.healthySince) >= time.Duration(p.RecoveryStableSeconds)*time.Second {
			status.Incident = false
			h.MemoryState.Incident = false
			audit.Record(h.resourceEvent(info.ID, "host.memory.recovered", "", "", "succeeded"))
			h.event("Host", "memory recovered", "Memory stabilized. Quarantined containers still require manual release.")
			return false
		}
		status.Message = "Stops paused. Waiting for stable RAM above the recovery threshold."
		return enforce
	}
	status.Incident = true
	h.MemoryState.Incident = enforce
	h.healthySince = time.Time{}
	v, reason := chooseMemoryTarget(*p, status.Inventory, ram, h.MemoryState.Bindings, h.MemoryState.Quarantined)
	status.NextID, status.Message = v.ID, reason
	if !enforce {
		if v.ID != "" {
			status.Message = "Observe only. " + reason
		}
		return false
	}
	// Allow the normal planner to prove a previous Recreate before another
	// stop. Never act while identity, deployment or prior write is unknown.
	if len(h.Recoveries) > 0 || len(runtimepolicy.RecoveryRecords(info.ID)) > 0 || len(s.resolved) > 0 {
		status.Message = "Waiting for Recreate verification before stopping a workload."
		status.NextID = ""
		return false
	}
	if v.ID == "" {
		return true
	}
	if h.needsSave {
		status.Message = "Waiting for the resource journal to be saved."
		status.NextID = ""
		return true
	}
	if h.Changes[v.ID].Pending != nil {
		status.Message = "Waiting for the previous resource update to be verified."
		return false
	}
	if err := c.quarantineOne(ctx, ep, cli, info, h, s, v, *p); err != nil {
		status.Message = err.Error()
		audit.Record(h.resourceEvent(info.ID, "container.quarantine", v.ID, v.Name, "unknown"))
		h.event(v.Name, "memory hold", status.Message)
	} else {
		status.Message = "Stopped " + v.Name + ". Waiting for a fresh host sample before another decision."
	}
	status.NextID = ""
	return true
}

func (c *Controller) commitJournal(daemon string, h *host, record quarantined) error {
	next := h.saved
	next.MemoryState.Quarantined = maps.Clone(h.MemoryState.Quarantined)
	if next.MemoryState.Quarantined == nil {
		next.MemoryState.Quarantined = map[string]quarantined{}
	}
	next.MemoryState.Quarantined[record.ID] = record
	if err := c.save(daemon, next); err != nil {
		return errors.New("cannot persist memory quarantine")
	}
	h.MemoryState = next.MemoryState
	h.MemoryState.publish(daemon)
	return nil
}

func stoppedForMemory(item container.InspectResponse, id string) bool {
	return item.ContainerJSONBase != nil && item.ID == id && item.HostConfig != nil && item.HostConfig.RestartPolicy.IsNone() && item.State != nil &&
		!item.State.Running && !item.State.Dead && !item.State.Restarting && !item.State.Paused && item.State.Status == container.StateExited
}

// Do not replay a stop after a crash or a lost response. A later positive
// observation of the exact stopped ID can settle the outstanding intent.
func (c *Controller) confirmQuarantines(ctx context.Context, cli engine, daemon string, h *host, s workloadSnapshot) bool {
	for _, summary := range s.items {
		if q, ok := h.MemoryState.Quarantined[summary.ID]; ok && q.Phase == "stopped" && summary.State != "exited" {
			q.Phase = "uncertain"
			if err := c.commitJournal(daemon, h, q); err == nil {
				h.event(q.Name, "memory hold", "Previously stopped container changed state outside the controller. Manual review required.")
			}
			return false
		}
	}
	for _, q := range h.MemoryState.Quarantined {
		if q.Phase == "stopped" {
			continue
		}
		item, err := cli.ContainerInspect(ctx, q.ID)
		if err != nil || !stoppedForMemory(item, q.ID) {
			return false
		}
		q.Phase = "stopped"
		if c.commitJournal(daemon, h, q) != nil {
			return false
		}
		audit.Record(h.resourceEvent(daemon, "container.quarantine", q.ID, q.Name, "succeeded"))
		h.event(q.Name, "quarantined", "Verified the previous memory stop. Manual release required.")
		return false
	}
	return true
}

func (c *Controller) releaseMemory(ctx context.Context, cli engine, h *host, info system.Info, id string) (Status, error) {
	release, err := runtimepolicy.LockHost(ctx, info.ID)
	if err != nil {
		return Status{}, err
	}
	defer release()
	q, ok := h.MemoryState.Quarantined[id]
	if !ok {
		return Status{}, fmt.Errorf("%w: reload the current quarantine list", ErrConflict)
	}
	item, err := cli.ContainerInspect(ctx, id)
	if !errdefs.IsNotFound(err) {
		if err != nil || item.ContainerJSONBase == nil || item.ID != id || item.State == nil || item.State.Restarting {
			return Status{}, fmt.Errorf("%w: cannot verify quarantine identity", ErrConflict)
		}
		if item.State.Running && h.Policy.MemoryProtection != nil && h.Policy.MemoryProtection.Mode == "enforce" {
			return Status{}, fmt.Errorf("%w: pause automatic stops before releasing a running container", ErrConflict)
		}
	}
	next := h.saved
	next.MemoryState.Quarantined = maps.Clone(h.MemoryState.Quarantined)
	delete(next.MemoryState.Quarantined, id)
	next.Revision++
	eventHost := host{saved: next}
	eventHost.event(q.Name, "released", "Administrator released the quarantine. Docker restart settings were left unchanged.")
	if err := c.save(info.ID, eventHost.saved); err != nil {
		return Status{}, err
	}
	trace.Enrich(ctx, func(e *audit.Event) {
		e.Action = "container.quarantine.release"
		e.TargetType = "container"
		e.TargetID = q.ID
		e.ContainerID = q.ID
		e.TargetName = q.Name
		e.HostID = info.ID
		e.Revision = fmt.Sprint(next.Revision)
	})
	h.saved = eventHost.saved
	h.MemoryState.publish(info.ID)
	h.needsSave = false
	if h.Policy.MemoryProtection != nil && h.Policy.Mode != "inherit" {
		h.protection.Sync = "pending"
		h.protection.NextID = ""
	}
	if enforcing(h.Policy) {
		runtimepolicy.SetGate(info.ID, h.Policy, time.Time{}, "unavailable", 0)
	}
	return h.status(info), nil
}

type signalEngine interface {
	ContainerKill(context.Context, string, string) error
}

func verifiedProcess(v MemoryItem, item container.InspectResponse) bool {
	if item.ContainerJSONBase == nil || item.ID != v.ID || item.Name != "/"+v.Name || item.Config == nil || item.HostConfig == nil || item.State == nil ||
		!item.State.Running || item.State.Paused || item.State.Dead || item.State.Restarting || item.State.Status != container.StateRunning || item.State.StartedAt == "" || item.State.Pid <= 0 ||
		item.HostConfig.AutoRemove || docker.IsManagedComposeBuilder(item) || docker.IsManagedGateway(item) {
		return false
	}
	labels := item.Config.Labels
	if labels["com.docker.compose.project"] != v.Stack || labels["com.docker.compose.service"] != v.Service || labels["io.portainer.memory.protected"] == "true" {
		return false
	}
	image := strings.ToLower(item.Config.Image)
	return !strings.Contains(image, "portainer/agent") && !strings.Contains(image, "portainer/portainer") && !strings.Contains(image, "orggem/portainer") && (v.Collector || !docker.IsManagedLogCollector(item))
}

func (c *Controller) checkStop(ctx context.Context, ep *portainer.Endpoint, cli engine, info system.Info, h *host, v MemoryItem, p memorypriority.Policy) (container.InspectResponse, error) {
	fail := func(reason string) (container.InspectResponse, error) {
		return container.InspectResponse{}, errors.New(reason)
	}
	now, err := cli.Info(ctx)
	if err != nil || now.ID != info.ID || now.MemTotal != info.MemTotal || unsupported(now) != "" {
		return fail("Docker host changed. Stop suspended.")
	}
	collector, err := c.collector(ep.ID, info.ID)
	if err != nil || v.Collector != (collector == v.ID) {
		return fail("Collector registration changed. Stop suspended.")
	}
	deployments := runtimepolicy.SnapshotDeployments(info.ID)
	items, err := cli.ContainerList(ctx, container.ListOptions{All: true})
	if err != nil {
		return fail("Cannot verify the current replica count.")
	}
	for _, item := range items {
		if deployments.Covers(item) && (item.ID == v.ID || v.Stack != "" && v.Stack == item.Labels["com.docker.compose.project"]) {
			return fail("Deployment in progress. Stop suspended.")
		}
	}
	item, err := cli.ContainerInspect(ctx, v.ID)
	if err != nil || !verifiedProcess(v, item) {
		return fail("Cannot verify a stable stop candidate.")
	}
	mem, err := c.memory(ctx, ep)
	if err != nil || mem.Total <= 0 || mem.Total < info.MemTotal-info.MemTotal/20 || mem.Total > info.MemTotal+info.MemTotal/20 || mem.Available < 0 || mem.Available > mem.Total {
		return fail("Live host memory could not be verified.")
	}
	pending := maps.Clone(h.MemoryState.Quarantined)
	delete(pending, v.ID)
	best, _ := chooseMemoryTarget(p, memoryInventory(items, collector), mem.Available>>20, h.MemoryState.Bindings, pending)
	if time.Since(h.sample.At) > 45*time.Second || best.ID != v.ID || best.binding() != v.binding() || ctx.Err() != nil {
		return fail("Available memory or stop order changed. Waiting for another sample.")
	}
	return item, nil
}

func (c *Controller) quarantineOne(ctx context.Context, ep *portainer.Endpoint, cli engine, info system.Info, h *host, s workloadSnapshot, v MemoryItem, p memorypriority.Policy) error {
	sender, ok := cli.(signalEngine)
	if !ok || c.memory == nil {
		return errors.New("Safe Docker signal or memory verification unavailable.")
	}
	for _, item := range s.items {
		if s.deployments.Covers(item) && (item.ID == v.ID || v.Stack != "" && item.Labels["com.docker.compose.project"] == v.Stack) {
			return errors.New("Workload deployment in progress.")
		}
	}
	before, err := c.checkStop(ctx, ep, cli, info, h, v, p)
	if err != nil {
		return err
	}
	rp := before.HostConfig.RestartPolicy
	q := quarantined{QuarantineStatus: QuarantineStatus{ID: v.ID, Name: v.Name, At: time.Now().UTC(), Reason: fmt.Sprintf("Low host memory (%d MiB available)", h.sample.AvailableMiB), Phase: "pending", RestartPolicy: string(rp.Name)}, Stack: v.Stack, Service: v.Service, StartedAt: before.State.StartedAt}
	if rp.MaximumRetryCount > 0 {
		q.RestartPolicy += fmt.Sprintf(":%d", rp.MaximumRetryCount)
	}
	if err := c.commitJournal(info.ID, h, q); err != nil {
		return err
	}
	if !rp.IsNone() {
		_, _ = cli.ContainerUpdate(ctx, v.ID, container.UpdateConfig{RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyDisabled}})
	}
	current, err := c.checkStop(ctx, ep, cli, info, h, v, p)
	if err != nil || !current.HostConfig.RestartPolicy.IsNone() || current.State.StartedAt != q.StartedAt || current.State.Pid != before.State.Pid || before.RestartCount != current.RestartCount {
		q.Phase = "uncertain"
		if saveErr := c.commitJournal(info.ID, h, q); saveErr != nil {
			return saveErr
		}
		return errors.New("Stop cancelled. Verify restart settings, identity and memory before manual release.")
	}
	// Docker Stop escalates to SIGKILL after a timeout. Only TERM is authorized.
	// Never restart or retry automatically on a lost reply.
	_ = sender.ContainerKill(ctx, v.ID, "SIGTERM")
	after, readErr := cli.ContainerInspect(ctx, v.ID)
	if readErr != nil || !stoppedForMemory(after, v.ID) {
		q.Phase = "uncertain"
		if err := c.commitJournal(info.ID, h, q); err != nil {
			return err
		}
		return errors.New("Stop requested. Awaiting Docker confirmation before any further stop.")
	}
	q.Phase = "stopped"
	if err := c.commitJournal(info.ID, h, q); err != nil {
		return err
	}
	audit.Record(h.resourceEvent(info.ID, "container.quarantine", q.ID, q.Name, "succeeded"))
	h.event(q.Name, "quarantined", q.Reason+". Manual release required.")
	return nil
}
