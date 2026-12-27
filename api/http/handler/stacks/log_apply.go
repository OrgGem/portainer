package stacks

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
	"github.com/google/uuid"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/portainer/portainer/api/stacks/logexport"
)

func routeKey(r logexport.CollectorRoute) string {
	return fmt.Sprintf("%s/%d/%s", r.Rule.ID, r.Rule.EnabledAt, r.Meta.ContainerID)
}
func digestOf(body []byte) string { return fmt.Sprintf("%x", sha256.Sum256(body)) }

// Preserve existing, still-authorized routes first when a service scales up.
func limitRoutes(routes []logexport.CollectorRoute, active []string) ([]logexport.CollectorRoute, int) {
	if len(routes) <= 32 {
		return routes, 0
	}
	slices.SortStableFunc(routes, func(a, b logexport.CollectorRoute) int {
		x, y := slices.Contains(active, routeKey(a)), slices.Contains(active, routeKey(b))
		if x == y {
			return 0
		}
		if x {
			return -1
		}
		return 1
	})
	return routes[:32], len(routes) - 32
}

func hasRevocation(status collectorStatus, routes []logexport.CollectorRoute) bool {
	if status.PendingStop {
		return true
	}
	for _, keys := range [][]string{status.ActiveRoutes, status.PendingRoutes} {
		for _, key := range keys {
			if !slices.ContainsFunc(routes, func(r logexport.CollectorRoute) bool { return routeKey(r) == key }) {
				return true
			}
		}
	}
	// A legacy record only contains per-rule counts.
	if status.AppliedRevision == 0 {
		for id, n := range status.Readers {
			for _, r := range routes {
				if r.Rule.ID == id {
					n--
				}
			}
			if n > 0 {
				return true
			}
		}
	}
	return false
}

func (h *Handler) applyCollector(ctx context.Context, ep *portainer.Endpoint, d *client.Client, status collectorStatus, action string, v container.InspectResponse) collectorStatus {
	c, err := logexport.Read(h.DataStore, ep.ID)
	if err != nil {
		status.Problem = "Cannot read approved rules"
		return status
	}
	previous := status.collectorRegistration
	var routes []logexport.CollectorRoute
	if status.External == nil || !status.Paused {
		routes, err = h.collectorRoutes(ctx, d, ep, c)
	}
	// Even if inventory is temporarily unavailable, a revocation must be
	// actionable without stopping a container that may also run the Agent.
	if err != nil && status.External != nil && (status.PendingStop || h.approvalRevoked(c)) {
		status.Paused, status.PendingStop, status.SyncState = true, true, "Pending"
		routes, err = nil, nil
	}
	if err != nil {
		status.Problem = "Cannot verify Docker sources. Retrying without applying an incomplete list"
		if status.PendingStop || h.approvalRevoked(c) {
			stopForRevocation(ctx, d, &status)
		}
		return status
	}
	oldQuota := status.QuotaSuspended
	routes = h.localRoutes(&status, routes)
	oldCapacity := status.PendingCapacity
	routes, status.PendingCapacity = limitRoutes(routes, status.ActiveRoutes)
	cfg, err := logexport.CollectorConfig(routes)
	if err != nil && status.External != nil && hasRevocation(status, routes) {
		status.Paused, status.PendingStop, status.SyncState = true, true, "Pending"
		routes = nil
		cfg, err = logexport.CollectorConfig(nil)
	}
	if err != nil {
		status.Problem = "Invalid collector configuration"
		if hasRevocation(status, routes) {
			stopForRevocation(ctx, d, &status)
		}
		return status
	}
	logical := digestOf(cfg)
	if action == "reconcile" && status.SyncState != "Pending" && !rollbackNeeded(status) && status.DesiredDigest == logical && status.RetryAfter > time.Now().Unix() && !hasRevocation(status, routes) {
		status.Problem = status.LastError
		return status
	}
	target := &dockerApply{d: d, ep: ep.ID, reg: status.collectorRegistration}
	defer target.close()
	if oldQuota == status.QuotaSuspended && oldCapacity == status.PendingCapacity && status.Running && (status.SyncState == "Synced" || status.External != nil && status.Paused && status.SyncState == "Paused") && status.AppliedRevision == status.DesiredRevision &&
		status.Digest == logical && !status.PendingStop && action == "reconcile" && v.State.StartedAt == status.StartedAt {
		if time.Since(time.Unix(status.LastVerified, 0)) < 5*time.Minute {
			return status
		}
		// Audit the file periodically even in the absence of routing changes.
		data, err := target.read(ctx, "/config/managed.json")
		if err != nil {
			status.Problem = "Cannot verify the collector configuration"
			return status
		}
		if digestOf(data) == status.FileSHA {
			status.LastVerified = time.Now().Unix()
			if h.DataStore.Connection().UpdateObject(logexport.Bucket, collectorKey(ep.ID), &status.collectorRegistration) != nil {
				status.Problem = "Cannot persist collector verification"
			}
			return status
		}
	}
	// Existing agents only switch to hot reload on explicit pilot enrollment.
	if status.Running && !status.HotReload && status.SyncState == "" && status.Digest == logical && action == "reconcile" {
		return status
	}

	save := func(next collectorRegistration) error {
		err := h.DataStore.Connection().UpdateTx(func(tx portainer.Transaction) error {
			var current collectorRegistration
			if err := tx.GetObject(logexport.Bucket, collectorKey(ep.ID), &current); err != nil {
				return err
			}
			if current.HostID != previous.HostID || current.Paused != previous.Paused || current.ContainerID != previous.ContainerID || current.DesiredRevision != previous.DesiredRevision || current.OperationID != previous.OperationID {
				return logexport.ErrConflict
			}
			return tx.UpdateObject(logexport.Bucket, collectorKey(ep.ID), &next)
		})
		if err == nil {
			previous = next
		}
		return err
	}
	if !rollbackNeeded(status) || hasRevocation(status, routes) || status.DesiredDigest != logical || !status.Running {
		status = applyRevision(ctx, target, status, cfg, routes, save)
	}
	if !rollbackNeeded(status) {
		return status
	}
	// The verification deadline may already have consumed the request
	// budget. Recovery is bounded independently of the HTTP connection.
	recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), 22*time.Second)
	defer cancel()
	// Rollback may follow a successfully staged but unacknowledged candidate.
	target.reg.AttemptSHA = status.AttemptSHA
	target.reg.ExternalStagedSHA = status.ExternalStagedSHA
	return restoreCollector(recovery, target, status, save, func() ([]logexport.CollectorRoute, error) {
		latest, err := logexport.Read(h.DataStore, ep.ID)
		if err != nil {
			return nil, err
		}
		fresh, err := h.collectorRoutes(recovery, d, ep, latest)
		return h.localRoutes(&status, fresh), err
	})
}

// A failed Docker listing must not mask an independently known loss of
// administrator rights. A failed user lookup is treated conservatively.
func (h *Handler) approvalRevoked(c logexport.Config) bool {
	return h.DataStore.ViewTx(func(tx dataservices.DataStoreTx) error {
		for _, r := range c.Rules {
			if r.EnabledBy != 0 {
				user, err := tx.User().Read(r.EnabledBy)
				if err != nil {
					return err
				}
				if user == nil || user.Role != portainer.AdministratorRole {
					return logexport.ErrInvalid
				}
			}
		}
		return nil
	}) != nil
}

func stopForRevocation(ctx context.Context, d *client.Client, s *collectorStatus) {
	if s.External != nil {
		s.Problem += ". External Vector may still be exporting. Verify its configuration immediately"
		return
	}
	if !s.Running {
		return
	}
	limited, cancel := context.WithTimeout(context.WithoutCancel(ctx), 12*time.Second)
	defer cancel()
	if stopCollector(limited, d, s.ContainerID) == nil {
		if v, err := d.ContainerInspect(limited, s.ContainerID); err == nil && v.State != nil && !v.State.Running && !v.State.Restarting {
			s.Running = false
			s.Problem += ". Collector stopped to prevent continued export"
			return
		}
	}
	s.Problem += ". Stop unconfirmed, previous exports may continue"
}

type revisionTarget interface {
	stage(context.Context, []byte, []logexport.Rule) error
	read(context.Context, string) ([]byte, error)
	process(context.Context) (string, error)
	activate(context.Context, bool) error
	halt(context.Context) error
}

// Each attempt has a new UUID, including retries of A -> B -> A. A previous
// ACK or a successful Docker API response cannot complete the operation.
func applyRevision(ctx context.Context, target revisionTarget, s collectorStatus, cfg []byte, routes []logexport.CollectorRoute, save func(collectorRegistration) error) collectorStatus {
	return runRevision(ctx, target, s, cfg, routes, save, false)
}

func runRevision(ctx context.Context, target revisionTarget, s collectorStatus, cfg []byte, routes []logexport.CollectorRoute, save func(collectorRegistration) error, rollback bool) collectorStatus {
	revoke := !rollback && hasRevocation(s, routes)
	fail := func(reason string) collectorStatus {
		// An ambiguous Docker response may arrive after activation. Keep
		// the attempt for ACK recovery unless a revocation requires a halt.
		if rollback {
			return haltAfterRollback(ctx, target, s, save, reason)
		}
		if s.SyncState != "Verifying" || revoke {
			s.SyncState = "Failed"
		}
		s.Failures = min(s.Failures, 4) + 1
		s.RetryAfter = time.Now().Add(collectorInterval << (s.Failures - 1)).Unix()
		s.Problem = reason
		if revoke {
			s.PendingStop = true
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 12*time.Second)
			defer cancel()
			if target.halt(cleanup) == nil {
				s.Running = false
				s.Problem += ". Collector stopped for pending revocation"
			} else {
				s.Problem += ". Previous exports may still be active"
			}
		}
		s.LastError = s.Problem
		if save(s.collectorRegistration) != nil {
			s.Problem += ". Could not record failure"
		}
		return s
	}
	logical := digestOf(cfg)
	reload := s.Running && s.HotReload
	var generation string
	var err error
	if reload {
		generation, err = target.process(ctx)
		if err != nil {
			return fail("Cannot verify running collector")
		}
	}
	baseline := s.ReloadCount
	if generation == "" || generation != s.StartedAt {
		baseline = 0
	}
	if s.OperationID != "" {
		// A crash can leave the live counter ahead of the last database commit.
		ack, readErr := target.read(ctx, logexport.AckFile)
		if readErr == nil && reload && s.AttemptStart == generation {
			count, ok := logexport.AckCounter(ack, s.AttemptRevision, s.OperationID, s.AttemptReload, s.Baseline)
			if ok && s.AttemptReload && count > baseline {
				baseline = count
			}
			recoverDesired := !rollback && s.AttemptRevision == s.DesiredRevision && s.SyncState == "Verifying" && s.DesiredDigest == logical
			recoverPrevious := rollback && s.SyncState == rollingBack && s.AttemptRevision == s.AppliedRevision && s.Digest == logical
			if ok && (recoverDesired || recoverPrevious) {
				file, fileErr := target.read(ctx, "/config/managed.json")
				current, processErr := target.process(ctx)
				if fileErr == nil && digestOf(file) == s.AttemptSHA && processErr == nil && current == generation {
					confirmed := confirmRevision(s, logical, generation, count, routes, rollback)
					if save(confirmed.collectorRegistration) != nil {
						s.Problem = "Database confirmation pending"
						return s
					}
					return confirmed
				}
			}
		}
	}
	if rollback {
		s.SyncState = rollingBack
		s.AttemptRevision = s.AppliedRevision
	} else {
		if s.DesiredRevision == 0 || s.SyncState != "Pending" && (s.DesiredDigest != logical || s.DesiredRevision == s.AppliedRevision) {
			s.DesiredRevision++
		}
		if s.DesiredDigest != logical {
			s.Failures = 0
		}
		s.RetryAfter = 0
		s.DesiredDigest = logical
		s.SyncState = "Applying"
		s.LastError = ""
		s.PendingStop = revoke
		s.PendingRoutes = nil
		s.AttemptRevision = s.DesiredRevision
	}
	s.OperationID = uuid.NewString()
	s.AttemptStart = generation
	s.AttemptReload = reload
	s.Baseline = baseline
	rules := make([]logexport.Rule, 0, len(routes))
	for _, r := range routes {
		if !rollback {
			s.PendingRoutes = append(s.PendingRoutes, routeKey(r))
		}
		rules = append(rules, r.Rule)
	}
	body, err := logexport.WithAcknowledgement(cfg, s.AttemptRevision, s.OperationID)
	if err != nil {
		return fail("Cannot build managed configuration")
	}
	// Before replacing the durable attempt, remember which known file is
	// actually present. A crash or validation error before the next atomic
	// rename must leave this file eligible for a safe retry.
	if s.External != nil && s.AttemptSHA != "" && s.AttemptSHA != s.FileSHA {
		current, err := target.read(ctx, "/config/managed.json")
		if err != nil {
			return fail("Cannot verify the previous external Vector file")
		}
		observed := digestOf(current)
		if observed != s.FileSHA && observed != s.AttemptSHA && observed != s.ExternalStagedSHA {
			return fail("External managed.json changed. Restore the previous configuration before syncing")
		}
		s.ExternalStagedSHA = observed
	}
	s.AttemptSHA = digestOf(body)
	if save(s.collectorRegistration) != nil {
		return fail("Cannot persist pending configuration")
	}
	if err := target.stage(ctx, body, rules); err != nil {
		if errors.Is(err, logexport.ErrInvalid) {
			return fail(err.Error())
		}
		return fail("Cannot stage or validate Vector configuration")
	}
	expected := s.AttemptSHA
	matches := func() bool {
		data, err := target.read(ctx, "/config/managed.json")
		return err == nil && digestOf(data) == expected
	}
	if !matches() {
		return fail("Configuration file checksum mismatch")
	}
	if !rollback {
		s.SyncState = "Verifying"
	}
	if save(s.collectorRegistration) != nil {
		return fail("Cannot record verification state")
	}
	if err := target.activate(ctx, reload); err != nil {
		return fail("Cannot activate Vector configuration")
	}
	if !reload {
		generation, err = target.process(ctx)
		if err != nil {
			return fail("Cannot verify collector startup")
		}
		s.AttemptStart = generation
		if save(s.collectorRegistration) != nil {
			return fail("Cannot verify startup generation")
		}
	}
	verify, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tick := time.NewTicker(350 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-verify.Done():
			if !rollback && reload && !revoke && s.AppliedRevision != 0 && generation == s.StartedAt {
				s.SyncState = rollbackPending
				s.LastError = "Vector did not acknowledge the new configuration"
				s.Problem = s.LastError
				if save(s.collectorRegistration) != nil {
					s.SyncState = "Verifying"
					s.Problem += ". Could not record rollback intent"
				}
				return s
			}
			return fail("Vector acknowledgement timed out")
		case <-tick.C:
		}
		ack, err := target.read(verify, logexport.AckFile)
		if err != nil {
			continue
		}
		counter, ok := logexport.AckCounter(ack, s.AttemptRevision, s.OperationID, reload, s.Baseline)
		if !ok {
			continue
		}
		current, err := target.process(ctx)
		if err != nil || current == "" || current != generation || !matches() {
			return fail("Collector or file changed during verification")
		}
		confirmed := confirmRevision(s, logical, generation, counter, routes, rollback)
		if err := save(confirmed.collectorRegistration); err != nil {
			s.Problem = "Vector acknowledged the configuration. Database confirmation pending"
			return s
		}
		return confirmed
	}
}

func confirmRevision(s collectorStatus, logical, generation string, counter uint64, routes []logexport.CollectorRoute, rollback bool) collectorStatus {
	s.StartedAt = generation
	s.ReloadCount = counter
	s.LastVerified = time.Now().Unix()
	s.FileSHA = s.AttemptSHA
	s.ExternalStagedSHA = ""
	s.Running = true
	if rollback {
		// Only the previous revision was verified. Leave the desired
		// version outstanding, including when the two logical digests match.
		s.PendingRoutes = nil
		s.SyncState = rolledBack
		s.Problem = "Vector did not confirm the requested configuration. Restored the last verified revision"
		s.LastError = s.Problem
		s.Failures = min(s.Failures, 4) + 1
		s.RetryAfter = time.Now().Add(collectorInterval << (s.Failures - 1)).Unix()
		return s
	}
	// Persist evidence that the live lower bound was in place before
	// cutover. A retry of a published replay must not replace this evidence
	// with the later timestamp of a manual sync.
	if s.ReplayState == replayPending && !s.ReplayReady && !s.QuotaSuspended && s.Migration == localReview {
		s.ReplayReady = time.Now().UnixNano() < s.CutoverAt
	}
	s.AppliedRevision = s.DesiredRevision
	s.Failures = 0
	s.RetryAfter = 0
	s.Applied = s.LastVerified
	s.Digest = logical
	s.ActiveRoutes = s.PendingRoutes
	s.PendingRoutes = nil
	s.Readers = map[string]int{}
	s.JSONFileSegments = map[string]int64{}
	for _, r := range routes {
		s.Readers[r.Rule.ID]++
		if size := r.JSONFileSegmentBytes; size > 0 && (s.JSONFileSegments[r.Rule.ID] == 0 || size < s.JSONFileSegments[r.Rule.ID]) {
			s.JSONFileSegments[r.Rule.ID] = size
		}
	}
	s.PendingStop = false
	s.StoppingRules = nil
	s.SyncState = "Synced"
	if s.External != nil && s.Paused {
		s.SyncState = "Paused"
	}
	s.LastError = ""
	s.Problem = ""
	return s
}

type dockerApply struct {
	d           *client.Client
	ep          portainer.EndpointID
	reg         collectorRegistration
	reader      collectorReader
	cleanup     func()
	verifyChild bool
}

func (t *dockerApply) close() {
	if t.cleanup != nil {
		t.cleanup()
	}
}
func (t *dockerApply) stage(ctx context.Context, body []byte, rules []logexport.Rule) error {
	if t.reader.trim {
		if err := trimAcknowledgements(ctx, t.d, t.reg); err != nil {
			return err
		}
		t.reader.trim = false
	}
	return stageCollector(ctx, t.d, t.reg, body, rules)
}
func (t *dockerApply) read(ctx context.Context, path string) ([]byte, error) {
	if t.cleanup == nil {
		var err error
		t.reader, t.cleanup, err = openReader(ctx, t.d, t.reg)
		if err != nil {
			return nil, err
		}
	}
	return t.reader.read(ctx, path)
}
func (t *dockerApply) process(ctx context.Context) (string, error) {
	info, err := t.d.Info(ctx)
	if err != nil || info.ID != t.reg.HostID {
		return "", logexport.ErrInvalid
	}
	v, err := t.d.ContainerInspect(ctx, t.reg.ContainerID)
	if err != nil || !ownsCollector(v, t.reg, t.ep) || !t.reg.Runtime.Matches(v) ||
		!v.State.Running || v.State.Restarting || v.State.Paused || v.State.StartedAt == "" {
		return "", logexport.ErrInvalid
	}
	if t.verifyChild {
		if err := externalVectorCurrent(ctx, t.d, t.reg.ContainerID); err != nil {
			return "", err
		}
	}
	return v.State.StartedAt, nil
}
func (t *dockerApply) activate(ctx context.Context, reload bool) error {
	if t.reg.External != nil {
		if !reload {
			return logexport.ErrInvalid
		}
		t.verifyChild = true
		return externalVectorProcess(ctx, t.d, t.reg.ContainerID, true)
	}
	if runtimepolicy.GuardsHost(t.reg.HostID) {
		hold, err := runtimepolicy.BeginLifecycle(ctx, t.reg.HostID, runtimepolicy.Quarantine{ID: t.reg.ContainerID, Name: collectorName})
		if err != nil {
			return err
		}
		defer hold.Close()
	}
	if reload {
		return t.d.ContainerKill(ctx, t.reg.ContainerID, "SIGHUP")
	}
	if err := stopCollector(ctx, t.d, t.reg.ContainerID); err != nil {
		return err
	}
	return t.d.ContainerStart(ctx, t.reg.ContainerID, container.StartOptions{})
}
func (t *dockerApply) halt(ctx context.Context) error {
	if t.reg.External != nil {
		return logexport.ErrInvalid
	}
	if err := stopCollector(ctx, t.d, t.reg.ContainerID); err != nil {
		return err
	}
	v, err := t.d.ContainerInspect(ctx, t.reg.ContainerID)
	if err != nil || !ownsCollector(v, t.reg, t.ep) || v.State.Running || v.State.Restarting {
		return logexport.ErrInvalid
	}
	return nil
}
