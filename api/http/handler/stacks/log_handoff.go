package stacks

import (
	"context"
	"errors"
	"os"
	"slices"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/client"
	"github.com/google/uuid"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/stacks/logexport"
)

const (
	localDraining = "Draining"
	localReview   = "Review"
	localManaged  = "Managed"
)

type localReport struct {
	Version, Rules, Enabled, Routes, Destinations, Policies, Archives int
	LimitBytes, RemainingBytes                                        int64
	Blockers                                                          []string
}

func (r *localReport) block(message string) {
	if !slices.Contains(r.Blockers, message) {
		r.Blockers = append(r.Blockers, message)
	}
}

func (r *localReport) inspectRules(c logexport.Config) {
	r.Version, r.Rules, r.Destinations, r.Policies = c.Version, len(c.Rules), len(c.Destinations), len(c.Retention)
	for _, rule := range c.Rules {
		if rule.EnabledBy == 0 {
			continue
		}
		r.Enabled++
		if !c.HostRule(rule) {
			r.block("S3 and Loki require separate delivery checks. Keep this environment on the built-in writer.")
		}
	}
	if len(c.S3Bindings) > 0 || len(c.SearchBindings) > 0 || os.Getenv("PORTAINER_LOG_EXPORT_BUFFER_ROOT") != "" {
		r.block("Check S3 or Loki bindings and pending disk buffers before transferring this host.")
	}
}

// A second Local environment would share the same stdin writer and budget.
// Wait for separate writer isolation before allowing that topology.
func (h *Handler) migrationReport(ctx context.Context, d *client.Client, ep *portainer.Endpoint, requestedImage string) *localReport {
	r := &localReport{Blockers: []string{}}
	c, err := logexport.Read(h.DataStore, ep.ID)
	if err != nil {
		r.block("Cannot read rules")
		return r
	}
	r.inspectRules(c)
	rt := h.exports
	if rt == nil || rt.host == nil || rt.binary == "" {
		r.block("Check the Host mount and local Vector binary")
		return r
	}
	rt.archiveMu.Lock()
	for _, worker := range rt.archives {
		if worker.environment == ep.ID {
			r.Archives++
		}
	}
	rt.archiveMu.Unlock()
	if r.Archives > 0 {
		r.block("Wait for archive writers to finish")
	}
	r.LimitBytes = rt.host.LimitBytes()
	r.RemainingBytes, err = rt.host.CollectorRoom()
	if err != nil {
		r.block("Use a private filesystem with a hard capacity at or below the Host export quota")
	}
	if err == nil && r.RemainingBytes <= reserveBytes(r.LimitBytes) {
		r.block("Free space on the export filesystem before switching")
	}
	if h.approvalRevoked(c) {
		r.block("Check the administrator approvals for all enabled rules")
	}
	// The legacy Host writer is shared, even across Local endpoints.
	if err := h.DataStore.ViewTx(func(tx dataservices.DataStoreTx) error {
		list, err := tx.Endpoint().Endpoints()
		if err != nil {
			return err
		}
		for _, other := range list {
			if other.ID != ep.ID && other.Type == portainer.DockerEnvironment && logEnvironmentSupported(&other) {
				r.block("The Local pilot requires a single Unix socket environment per server")
			}
		}
		return nil
	}); err != nil {
		r.block("Cannot verify Local environments")
	}
	routes, err := h.collectorRoutes(ctx, d, ep, c)
	r.Routes = len(routes)
	if err != nil {
		r.block("Cannot verify Docker sources")
		return r
	}
	for _, rule := range c.Rules {
		if rule.EnabledBy != 0 && !slices.ContainsFunc(routes, func(t logexport.CollectorRoute) bool { return t.Rule.ID == rule.ID }) {
			r.block("Check missing sources, replica overrides or unapproved destinations")
		}
	}
	if len(routes) > 32 {
		r.block("Reduce the number of active replica routes to 32")
	}
	if len(r.Blockers) > 0 {
		return r
	}
	cfg, err := logexport.CollectorConfig(routes)
	if err == nil {
		cfg, err = logexport.WithAcknowledgement(cfg, 1, uuid.NewString())
	}
	if err != nil {
		r.block("Cannot compile the active Host rules")
		return r
	}
	img := resolveCollectorImage(requestedImage)
	if !validCollectorImage(img) || ensureImageWithAuth(ctx, d, h.DataStore, img) != nil {
		r.block("The selected Vector image is unavailable")
		return r
	}
	if verifyCollectorRuntime(ctx, d, img) != nil {
		r.block("Selected image must include /bin/sh and the vector binary (for example, an alpine Vector image)")
		return r
	}
	if err := checkLocalMount(ctx, d, rt.host, os.Getenv("PORTAINER_LOG_EXPORT_HOST_ROOT"), img); err != nil {
		r.block("Check PORTAINER_LOG_EXPORT_HOST_ROOT. Vector must be able to write to the same private directory as Portainer.")
		return r
	}
	// Validate the actual graph in a disposable config volume, never the
	// active collector's volume. No application logs are read here.
	volume := "portainer-check-" + uuid.NewString()
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = d.VolumeRemove(cleanup, volume+"-config", false)
	}()
	rules := make([]logexport.Rule, 0, len(routes))
	for _, route := range routes {
		rules = append(rules, route.Rule)
	}
	if writeImageConfig(ctx, d, volume, img, cfg, rules) != nil {
		r.block("Vector rejected the active rules or a filter expression")
	}
	return r
}

func checkLocalMount(ctx context.Context, d *client.Client, host *logexport.Host, path, imageRef string) error {
	return host.VerifyBind(path, func(name, nonce string) error {
		const script = `test -f "/exports/$1" && test ! -L "/exports/$1" && printf '%s' "$2" > "/exports/$1"`
		id, cleanup, err := newCollectorHelper(ctx, d, &container.Config{Image: imageRef, Entrypoint: []string{"/bin/sh", "-ec"}, Cmd: []string{script, "sh", name, nonce}},
			mount.Mount{Type: mount.TypeBind, Source: path, Target: "/exports"})
		if err != nil {
			return err
		}
		defer cleanup()
		return runCollectorHelper(ctx, d, id, nil)
	})
}

func reserveBytes(limit int64) int64 { return min(limit/20, 64<<20) }

func (h *Handler) localReady(reg collectorRegistration) bool {
	return reg.LocalExportRoot != "" && reg.LocalExportRoot == os.Getenv("PORTAINER_LOG_EXPORT_HOST_ROOT") && h.exports != nil && h.exports.host != nil && reg.LocalLimit == h.exports.host.LimitBytes()
}

func (h *Handler) localRoutes(s *collectorStatus, routes []logexport.CollectorRoute) []logexport.CollectorRoute {
	if s.LocalExportRoot == "" {
		return routes
	}
	s.QuotaSuspended = true
	if !h.localReady(s.collectorRegistration) || s.Migration == localDraining {
		return nil
	}
	free, err := h.exports.host.CollectorRoom()
	if err != nil || free <= reserveBytes(s.LocalLimit) {
		return nil
	}
	s.QuotaSuspended = false
	for i := range routes {
		if routes[i].Elastic != nil || routes[i].Loki != nil || routes[i].S3 != nil {
			s.QuotaSuspended = true
			return nil
		}
		routes[i].Since = s.CutoverAt
		routes[i].Until = s.ReturnAt
	}
	return routes
}

// Called with supervisor held. First end Docker reads, then let already
// accepted events drain through the route queues. No later pass can open
// a legacy reader while the registration exists.
func (rt *logRuntime) drainLocal(ctx context.Context, id portainer.EndpointID) error {
	for _, f := range rt.active {
		if f.environment != id {
			return errors.New("another environment is using the shared writer")
		}
	}
	for _, f := range rt.active {
		f.stopRead()
	}
	ticker := time.NewTicker(30 * time.Millisecond)
	defer ticker.Stop()
	for rt.workers.Load() != 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}

	return rt.host.Drain(ctx)
}

func (h *Handler) beginLocal(ctx context.Context, d *client.Client, ep *portainer.Endpoint, s collectorStatus, requestedImage string) collectorStatus {
	report := h.migrationReport(ctx, d, ep, requestedImage)
	s.Preflight = report
	if len(report.Blockers) != 0 {
		s.Problem = report.Blockers[0]
		return s
	}
	img := resolveCollectorImage(requestedImage)
	reg := collectorRegistration{Runtime: s.Runtime, HostID: s.HostID, Volume: "portainer-vector-" + uuid.NewString(), LocalExportRoot: os.Getenv("PORTAINER_LOG_EXPORT_HOST_ROOT"),
		Migration: localDraining, LocalLimit: report.LimitBytes, LocalVersion: report.Version, HotReload: true, InstalledImage: img}
	id, err := h.createCollectorImage(ctx, d, ep.ID, reg)
	if err != nil {
		s.Problem = "Cannot create the Local collector"
		return s
	}
	reg.ContainerID = id
	claimed := false
	defer func() {
		if !claimed {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			if d.ContainerRemove(cleanup, id, container.RemoveOptions{Force: true}) == nil {
				for _, suffix := range []string{"-config", "-data"} {
					_ = d.VolumeRemove(cleanup, reg.Volume+suffix, false)
				}
			}
		}
	}()
	// The only configuration allowed before durable ownership is idle.
	idle, err := logexport.CollectorConfig(nil)
	if err != nil {
		s.Problem = "Cannot build idle configuration"
		return s
	}
	target := &dockerApply{d: d, ep: ep.ID, reg: reg}
	defer target.close()
	ready := applyRevision(ctx, target, collectorStatus{collectorRegistration: reg}, idle, nil, func(collectorRegistration) error { return nil })
	if ready.SyncState != "Synced" {
		s.Problem = "Cannot verify idle collector. The built-in writer remains in use"
		return s
	}
	rt := h.exports
	rt.supervisor.Lock()
	defer rt.supervisor.Unlock()
	if !rt.hasReaders(report.Routes) {
		s.Problem = "Wait for all approved Host readers to become active before switching"
		return s
	}
	ready.ReplayStarted = time.Now().UnixNano()
	ready.ReplayState = replayPending
	ready.SyncState = "Pending"
	ready.DesiredRevision++
	if err := h.registerCollector(ep, ready.collectorRegistration); err != nil {
		s.Problem = "Cannot claim this host. Refresh the migration checks"
		return s
	}
	claimed = true
	return h.completeDrain(ctx, ep, ready)
}

func (h *Handler) completeDrain(ctx context.Context, ep *portainer.Endpoint, s collectorStatus) collectorStatus {
	if !h.localReady(s.collectorRegistration) {
		s.Problem = "Waiting for the built-in reader and writer to stop"
		return s
	}
	if err := h.exports.drainLocal(ctx, ep.ID); err != nil {
		if errors.Is(err, logexport.ErrCollector) && h.exports.workers.Load() == 0 && !h.exports.host.Live() {
			s.ReplayState = replayUncertain
		} else {
			s.Problem = "Waiting for the built-in reader and writer to stop"
			return s
		}
	}
	s.LastLegacyEvent = h.exports.lastHostEvent.Swap(0)
	rt := h.exports
	s.ReplayCursors = map[string]logexport.ReplayCursor{}
	for _, f := range rt.active {
		for _, r := range f.routes {
			key := replayKey(r.target)
			s.ReplayCursors[key] = r.cursor
			if r.unordered {
				s.ReplayState = replayUncertain
			}
		}
	}
	if s.ReplayStarted == 0 || s.ReplayStarted > time.Now().UnixNano() {
		s.ReplayState = replayUncertain
	}
	s.CutoverAt = max(time.Now().Add(8*time.Second).UnixNano(), s.LastLegacyEvent+1)
	s.Migration = localReview
	if err := h.DataStore.Connection().UpdateObject(logexport.Bucket, collectorKey(ep.ID), &s.collectorRegistration); err != nil {
		s.Problem = "Cannot persist the handoff. Vector remains idle"
	} else {
		for k, f := range rt.active {
			f.cancel()
			delete(rt.active, k)
		}
	}
	return s
}

func (h *Handler) revertLocal(ctx context.Context, d *client.Client, ep *portainer.Endpoint, s collectorStatus) collectorStatus {
	if !h.localReady(s.collectorRegistration) || !s.Paused || s.Running || s.SyncState != "Paused" {
		s.Problem = "Stop Vector and verify the original Host storage before returning to the built-in writer"
		return s
	}
	rt := h.exports
	rt.supervisor.Lock()
	defer rt.supervisor.Unlock()
	if err := checkLocalMount(ctx, d, rt.host, s.LocalExportRoot, s.InstalledImage); err != nil {
		s.Problem = "Cannot verify the original Host directory"
		return s
	}
	if s.ReturnAt != 0 && (time.Now().UnixNano() < s.ReturnAt || time.Since(time.Unix(0, s.ReturnAt)) > time.Minute || rt.host.Start() != nil) {
		s.Problem = "Cannot resume the planned return safely. Check Host storage and retained history before a manual stop and return"
		return s
	}
	// Hold every Docker stream behind a gate until ownership changes. If
	// opening a stream fails, the paused registration still owns ReturnAt,
	// including across a server restart. No partial readers can write yet.
	release := make(chan struct{})
	prepared := make(map[string]*logFeed)
	committed := false
	defer func() {
		if !committed {
			for _, f := range prepared {
				f.cancel()
			}
		}
	}()
	if s.ReturnAt > 0 {
		if len(rt.active) != 0 {
			s.Problem = "Local readers are already active"
			return s
		}
		cfg, err := logexport.Read(h.DataStore, ep.ID)
		if err != nil {
			s.Problem = "Cannot verify Host rules"
			return s
		}
		targets, err := h.exportTargets(ctx, ep, cfg, "")
		if err != nil || len(targets) != len(s.ActiveRoutes) {
			s.Problem = "Host routes changed during return"
			return s
		}
		wanted := make(map[string]exportTarget)
		for _, t := range targets {
			if t.elastic != nil || t.archive != nil || t.search != nil || !slices.Contains(s.ActiveRoutes, replayKey(t)) {
				s.Problem = "Host approval or source changed during return"
				return s
			}
			wanted[feedRouteKey(t)] = t
		}
		if len(wanted) != len(s.ActiveRoutes) {
			s.Problem = "Cannot identify every Host route"
			return s
		}
		wait, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		for key, group := range groupFeeds(wanted) {
			for {
				f := h.openFeed(rt, group, time.Unix(0, s.ReturnAt), time.Now(), release)
				prepared[key] = f
				select {
				case <-f.opened:
				case <-f.done:
					f.cancel()
					select {
					case <-time.After(250 * time.Millisecond):
						continue
					case <-wait.Done():
					}
				case <-wait.Done():
				}
				if wait.Err() != nil || !ended(f.opened) || ended(f.done) {
					s.Problem = "Cannot open all Docker streams. Vector remains paused at the return boundary"
					return s
				}
				break
			}
		}
	}
	if d.ContainerRemove(ctx, s.ContainerID, container.RemoveOptions{}) != nil || h.unregisterCollector(ep.ID, s.collectorRegistration) != nil {
		s.Problem = "Cannot release the collector. Built-in readers remain disabled"
		return s
	}
	rt.resumeAfter = time.Now()
	if s.ReturnAt > 0 {
		rt.active = prepared
		for _, f := range prepared {
			f.backlogUntil = rt.resumeAfter
		}
	}
	committed = true
	close(release)
	rt.refresh()
	return collectorStatus{collectorRegistration: collectorRegistration{HostID: s.HostID}, LocalPilot: true}
}

// A user confirmation must still correspond to the current Docker sources,
// approvals and file. A status obtained before an edit is not sufficient.
func (h *Handler) canAcceptLocal(ctx context.Context, d *client.Client, ep *portainer.Endpoint, s collectorStatus) bool {
	return s.Migration == localReview && s.ReplayState == replayComplete && s.ReturnAt == 0 && h.verifyLocal(ctx, d, ep, s)
}

func (h *Handler) verifyLocal(ctx context.Context, d *client.Client, ep *portainer.Endpoint, s collectorStatus) bool {
	if !s.Running || s.SyncState != "Synced" || s.QuotaSuspended || s.PendingCapacity != 0 ||
		s.PendingStop || s.AppliedRevision != s.DesiredRevision || !h.localReady(s.collectorRegistration) {
		return false
	}
	c, err := logexport.Read(h.DataStore, ep.ID)
	if err != nil || h.approvalRevoked(c) {
		return false
	}
	routes, err := h.collectorRoutes(ctx, d, ep, c)
	if err != nil {
		return false
	}
	routes = h.localRoutes(&s, routes)
	if s.QuotaSuspended {
		return false
	}
	for _, rule := range c.Rules {
		if rule.EnabledBy != 0 && s.Readers[rule.ID] == 0 {
			return false
		}
	}
	cfg, err := logexport.CollectorConfig(routes)
	if err != nil || digestOf(cfg) != s.Digest {
		return false
	}
	target := &dockerApply{d: d, reg: s.collectorRegistration, ep: ep.ID}
	defer target.close()
	file, err := target.read(ctx, "/config/managed.json")
	if err != nil || digestOf(file) != s.FileSHA {
		return false
	}
	generation, err := target.process(ctx)
	return err == nil && generation == s.StartedAt
}

// A planned return uses an exclusive upper bound in the live VRL program.
// Stop remains an immediate pause with no automatic replay. Never infer a
// cursor from the time Docker happens to acknowledge a stop.
func (h *Handler) returnLocal(ctx context.Context, d *client.Client, ep *portainer.Endpoint, s collectorStatus, v container.InspectResponse) collectorStatus {
	if (s.Migration != localManaged && s.Migration != localReview) || s.ReturnAt != 0 || s.Paused || !s.HotReload ||
		s.ReplayState != replayComplete || !h.verifyLocal(ctx, d, ep, s) {
		s.Problem = "Verify Local rules, collector and replay before scheduling a return"
		return s
	}
	if err := checkLocalMount(ctx, d, h.exports.host, s.LocalExportRoot, s.InstalledImage); err != nil {
		s.Problem = "Cannot verify the original Host directory"
		return s
	}
	s.ReturnAt = time.Now().Add(8 * time.Second).UnixNano()
	s = h.applyCollector(ctx, ep, d, s, "return", v)
	if s.Problem != "" || s.SyncState != "Synced" || s.QuotaSuspended || s.PendingCapacity != 0 || time.Now().UnixNano() >= s.ReturnAt {
		s.Problem = "Cannot confirm the return boundary in time. Sync configuration and review the Docker history"
		return s
	}
	select {
	case <-ctx.Done():
		s.Problem = "Return interrupted. Sync configuration and review the Docker history"
		return s
	case <-time.After(time.Until(time.Unix(0, s.ReturnAt).Add(time.Second))):
	}
	if !h.verifyLocal(ctx, d, ep, s) {
		s.Problem = "Local sources changed during return. Sync configuration and check Docker history"
		return s
	}
	target := dockerApply{d: d, ep: ep.ID, reg: s.collectorRegistration}
	if target.halt(ctx) != nil {
		s.Problem = "Cannot verify that Vector stopped at the return boundary"
		return s
	}
	s.Paused, s.Running, s.SyncState = true, false, "Paused"
	if h.DataStore.Connection().UpdateObject(logexport.Bucket, collectorKey(ep.ID), &s.collectorRegistration) != nil {
		s.Problem = "Cannot persist the stopped collector"
		return s
	}
	return h.revertLocal(ctx, d, ep, s)
}
