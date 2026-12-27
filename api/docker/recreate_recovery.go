package docker

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/portainer/portainer/api/docker/runtimepolicy"

	"github.com/containerd/errdefs"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/client"
	"github.com/rs/zerolog/log"
)

const recreateLabel = "io.portainer.recreate.id"

// RecreateHandoffError indicates a confirmed Start and a removed or
// confirmed stopped predecessor. The final response was unavailable, but
// callers can still transfer the original container's metadata by ID.
type RecreateHandoffError struct {
	ReplacementID string
	cause         error
}

func (e *RecreateHandoffError) Error() string { return e.cause.Error() }
func (e *RecreateHandoffError) Unwrap() error { return e.cause }

type recreateOperation struct {
	cli           *client.Client
	admission     *runtimepolicy.Admission
	original      container.InspectResponse
	detached      map[string]*network.EndpointSettings
	creationID    string
	stopUncertain bool
	newID         string
	keepNew       bool
	started       bool
}

// A disconnect from the caller or Agent does not establish whether the
// daemon applied the last request. Bound recovery separately from that request.
func recoveryContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
}

func (op *recreateOperation) pending(reason string) error {
	if op.stopUncertain {
		op.admission.MarkStopPending(op.original.State.StartedAt, reason)
	} else {
		op.admission.MarkRecoveryPending(op.newID, reason)
	}
	target := op.newID
	if target == "" {
		target = op.original.Name
	}
	return fmt.Errorf("recovery pending: %s. Inspect original %s and replacement %s before retrying", reason, op.original.ID, target)
}

// Names are not stable during a handoff. Only an exact ID with an
// unambiguous state may authorize cleanup or a start.
func (op *recreateOperation) inspect(ctx context.Context, id string) (container.InspectResponse, error) {
	item, err := op.cli.ContainerInspect(ctx, id)
	if err != nil {
		return container.InspectResponse{}, err
	}
	if item.ContainerJSONBase == nil || item.ID != id || item.State == nil || item.State.Paused || item.State.Restarting || item.State.Dead {
		return container.InspectResponse{}, errors.New("cannot confirm container identity or state")
	}
	switch item.State.Status {
	case container.StateDead, container.StatePaused, container.StateRestarting, container.StateRemoving:
		return container.InspectResponse{}, errors.New("cannot confirm stable container state")
	}
	return item, nil
}

// A successful Connect or Start only acknowledges the Docker request. Verify
// the exact operation and its limits against the resulting container by ID.
func (op *recreateOperation) matchesReplacement(next container.InspectResponse, planned *container.HostConfig) bool {
	return next.ContainerJSONBase != nil && next.ID == op.newID && next.Name == op.original.Name &&
		next.Config != nil && next.Config.Labels[recreateLabel] == op.creationID &&
		sameReservation(next.HostConfig, planned)
}

func (op *recreateOperation) start(ctx context.Context, planned *container.HostConfig) (*container.InspectResponse, error) {
	// An operator or restart policy may have brought the original back.
	check, cancel := context.WithTimeout(ctx, 10*time.Second)
	old, err := op.inspect(check, op.original.ID)
	cancel()
	if err != nil || old.State.Running {
		return nil, errors.New("cannot confirm the previous container is stopped")
	}
	// Network continuity also matters for unmanaged and Observe Only hosts.
	verifyNetworks := len(op.original.NetworkSettings.Networks) != 0
	if verifyNetworks || op.admission != nil && !op.admission.TrackingOnly() {
		check, cancel := context.WithTimeout(ctx, 10*time.Second)
		next, err := op.inspect(check, op.newID)
		cancel()
		if err != nil || next.State.Running || next.State.Status != "created" || !op.matchesReplacement(next, planned) {
			return nil, errors.New("cannot verify the replacement identity and resource limits before Start")
		}
		if !op.originalNetworksAttached(next) {
			return nil, errors.New("cannot verify all replacement networks before Start")
		}
	}
	if err := op.admission.VerifyReplacement(); err != nil {
		return nil, err
	}
	startErr := op.cli.ContainerStart(ctx, op.newID, container.StartOptions{})
	finish, done := recoveryContext(ctx)
	defer done()
	var next container.InspectResponse
	if startErr != nil || verifyNetworks {
		// A timeout can arrive after Docker has started the replacement.
		// Never run rollback against a confirmed or ambiguous Start.
		next, err = op.inspect(finish, op.newID)
		if startErr != nil && (errdefs.IsNotFound(err) || err == nil && !next.State.Running) {
			return nil, fmt.Errorf("start container error: %w", startErr)
		}
		op.keepNew = true
		if err != nil || !next.State.Running || next.State.Status != "" && next.State.Status != container.StateRunning ||
			verifyNetworks && !op.matchesReplacement(next, planned) {
			return nil, errors.Join(startErr, op.pending("cannot verify the replacement after Start"))
		}
	}
	if startErr != nil {
		old, err = op.inspect(finish, op.original.ID)
		if !errdefs.IsNotFound(err) && (err != nil || old.State.Running) {
			return nil, op.pending("replacement is running but previous container may still be active")
		}
	}
	op.keepNew = true
	op.started = true
	op.admission.MarkHandoffPending()
	if verifyNetworks && !op.originalNetworksAttached(next) {
		// Keep the stopped original. A later handoff must prove the same
		// network IDs again, whether it uses the policy journal or link queue.
		return nil, op.pending("restore all replacement networks before removing the previous container")
	}
	return op.complete(finish, planned)
}

func (op *recreateOperation) complete(ctx context.Context, planned *container.HostConfig) (*container.InspectResponse, error) {
	// Never remove a running original by force. A failed cleanup must
	// not tear down the replacement or lose the original's reservation.
	err := op.cli.ContainerRemove(ctx, op.original.ID, container.RemoveOptions{})
	removed := err == nil || errdefs.IsNotFound(err)
	if !removed {
		old, verifyErr := op.inspect(ctx, op.original.ID)
		removed = errdefs.IsNotFound(verifyErr)
		if !removed && (verifyErr != nil || old.State.Running) {
			return nil, op.pending("cannot confirm the previous container stayed stopped after Start")
		}
	}
	if removed && op.admission != nil {
		op.admission.CompleteReplacement()
	}
	item, _, err := op.cli.ContainerInspectWithRaw(ctx, op.newID, true)
	// A different ID or a confirmed deletion cannot be a handoff.
	if errdefs.IsNotFound(err) || item.ContainerJSONBase != nil && item.ID != "" && item.ID != op.newID {
		return nil, errors.Join(err, op.pending("cannot confirm the replacement identity after Start"))
	}
	// A last-minute disconnect during Remove must also block metadata
	// transfer. A fresh inspection can authorize the handoff on a retry.
	if len(op.original.NetworkSettings.Networks) != 0 && (err != nil || !op.matchesReplacement(item, planned) ||
		item.State == nil || !item.State.Running || item.State.Paused || item.State.Dead || item.State.Restarting ||
		item.State.Status != "" && item.State.Status != container.StateRunning || !op.originalNetworksAttached(item)) {
		return nil, errors.Join(err, op.pending("cannot confirm the running replacement and its networks before transferring links"))
	}
	if !removed {
		// Start and the stopped predecessor are confirmed even if the final
		// Inspect is lost. A fresh inventory must still verify both IDs,
		// states and resource ceilings before the hold can be narrowed.
		const reason = "previous container is stopped but removal failed"
		op.admission.MarkCleanupPending(op.newID, reason)
		log.Warn().Str("original", op.original.ID).Str("replacement", op.newID).Msg(reason)
	}
	if err != nil || item.ContainerJSONBase == nil || item.ID != op.newID || item.Config == nil {
		return nil, &RecreateHandoffError{
			ReplacementID: op.newID,
			cause:         errors.Join(errors.New("replacement started but final inspection failed"), err),
		}
	}
	return &item, nil
}

func (op *recreateOperation) rollbackOnError(ctx context.Context, cause *error) {
	if *cause == nil || op.keepNew {
		return
	}
	rollback, cancel := recoveryContext(ctx)
	defer cancel()
	if err := op.restore(rollback); err != nil {
		*cause = errors.Join(*cause, err)
	}
}

// Never stop or remove a container identified by name alone. After a lost
// Create response the name can already belong to a different operation.
func (op *recreateOperation) releaseReplacement(ctx context.Context) error {
	if op.creationID == "" {
		return nil
	}
	lostCreate := op.newID == ""
	if lostCreate {
		item, err := op.cli.ContainerInspect(ctx, strings.TrimPrefix(op.original.Name, "/"))
		if errdefs.IsNotFound(err) || (err == nil && item.ContainerJSONBase != nil && item.ID == op.original.ID) {
			return nil
		}
		// Never remove a bystander, even if it is stopped. An exact
		// marker lets us recover our own lost Create response by ID.
		if err != nil || item.ContainerJSONBase == nil || item.ID == "" || item.Name != op.original.Name ||
			item.Config == nil || item.Config.Labels[recreateLabel] != op.creationID {
			return op.pending("cannot establish ownership of the container name after Create")
		}
		op.newID = item.ID
		if item.State == nil || item.State.Status != "created" || item.State.Running {
			return op.pending("replacement no longer in its original created state")
		}
	}
	item, err := op.inspect(ctx, op.newID)
	if errdefs.IsNotFound(err) {
		return nil
	}
	if err != nil || item.State.Running {
		return op.pending("replacement may still be active")
	}
	if lostCreate && (item.Name != op.original.Name || item.State.Status != "created" || item.Config == nil ||
		item.Config.Labels[recreateLabel] != op.creationID) {
		return op.pending("replacement identity changed after Create")
	}
	// Require removal even for a stopped replacement. A delayed Start can
	// race the inspection. Non-force Remove fails if Start already succeeded.
	err = op.cli.ContainerRemove(ctx, op.newID, container.RemoveOptions{})
	if err != nil && !errdefs.IsNotFound(err) {
		if _, verifyErr := op.inspect(ctx, op.newID); !errdefs.IsNotFound(verifyErr) {
			return op.pending("cannot confirm removal of the replacement")
		}
	}
	return nil
}

// Docker can keep processing Stop after a client or proxy times out.
// Explicit refusals need no wait. Treat transport and server failures as
// inconclusive even if the first inspection still shows a running process.
func uncertainStop(err error) bool {
	return !(errdefs.IsInvalidArgument(err) || errdefs.IsNotFound(err) ||
		errdefs.IsPermissionDenied(err) || errdefs.IsUnauthorized(err) || errdefs.IsConflict(err))
}

func (op *recreateOperation) waitForStop(ctx context.Context) error {
	wait, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	for delay := 250 * time.Millisecond; ; delay = min(delay*2, 3*time.Second) {
		old, err := op.inspect(wait, op.original.ID)
		if err != nil && wait.Err() == nil && !errdefs.IsNotFound(err) {
			// An Agent may lose both the Stop response and the first
			// verification. Retry once, without ever replaying Stop.
			select {
			case <-wait.Done():
				return op.pending("cannot confirm the previous container after Stop")
			case <-time.After(250 * time.Millisecond):
				old, err = op.inspect(wait, op.original.ID)
			}
		}
		if err != nil || old.Name != op.original.Name {
			return op.pending("cannot confirm the previous container after Stop")
		}
		if old.State.StartedAt != op.original.State.StartedAt {
			// A newer process superseded the original. Do not start it again.
			return op.pending("previous container restarted independently during Stop")
		}
		if !old.State.Running {
			op.stopUncertain = false
			return nil
		}
		select {
		case <-wait.Done():
			return op.pending("Stop may still be in progress")
		case <-time.After(delay):
		}
	}
}

func (op *recreateOperation) restore(ctx context.Context) error {
	rollbackStart := time.Now()
	if err := op.releaseReplacement(ctx); err != nil {
		return err
	}
	if op.stopUncertain {
		if err := op.waitForStop(ctx); err != nil {
			return err
		}
	}
	id, name := op.original.ID, op.original.Name
	old, err := op.inspect(ctx, id)
	if err != nil {
		return op.pending("cannot confirm the previous container state")
	}
	if !op.sameOriginal(old) {
		return op.pending("previous container changed during recreation")
	}
	if old.Name != name {
		old, err = op.restoreName(ctx, old, rollbackStart)
		if err != nil {
			return err
		}
	}
	if len(op.detached) > 0 {
		old, err = op.restoreNetworks(ctx, old)
		if err != nil {
			return err
		}
	}
	if op.original.State.Running && !old.State.Running {
		// A successful Connect response is not proof of attachment. Never
		// restart a service with any of its original networks missing.
		if !op.originalNetworksAttached(old) {
			return op.pending("cannot restore all previous container networks before Start")
		}
		// Verify the outcome even after success. A lost response could
		// mean the process has already restarted; never issue a second Start.
		_ = op.cli.ContainerStart(ctx, id, container.StartOptions{})
		old, err = op.inspect(ctx, id)
		if err != nil {
			return op.pending("cannot verify restart of the previous container")
		}
	}
	if old.Name != name || old.State.Running != op.original.State.Running {
		return op.pending("cannot confirm the original name and running state")
	}
	if !op.originalNetworksAttached(old) {
		return op.pending("cannot restore all previous container networks")
	}
	op.admission.CompleteRestore()
	return nil
}

// Docker can reserve the name before a Create is visible to Inspect. Let the
// reservation resolve, then check the operation marker again. Never fall back
// to starting under "-old": another process may now own the service name.
func (op *recreateOperation) restoreName(ctx context.Context, old container.InspectResponse, rollbackStart time.Time) (container.InspectResponse, error) {
	start := time.Now()
	repair, cancel := context.WithDeadline(ctx, start.Add(8*time.Second))
	defer cancel()

	const (
		initialReads  = 2 // lookup by name, inspect the original ID
		conflictCalls = 4 // lookup, inspect original, rename, confirm
		repairCalls   = 5 // lookup, verify replacement ID, remove, inspect original, rename
	)
	slots := [...]time.Duration{0, 500 * time.Millisecond, 2 * time.Second, 4 * time.Second, 6 * time.Second}
	// A lost Create may appear just before the last probe. Keep the full
	// wait whenever possible: the delay may all be on the return path,
	// so issuing a lookup one round trip early can miss the new ID.
	// Reserve five calls up to and including the last Rename. Its
	// confirmation uses the outer rollback deadline even on timeout.
	roundTrip := start.Sub(rollbackStart) / initialReads
	deadline, _ := repair.Deadline()
	latest := deadline.Sub(rollbackStart) - repairCalls*roundTrip
	lastProbe := min(slots[len(slots)-1], latest)

	id, name := op.original.ID, op.original.Name
	reserved := false
	var lastRename time.Time
	for attempt, offset := range slots {
		var err error
		if attempt > 0 {
			// Space attempts from the previous request, not its response.
			// A slow Rename and its verification already consume that delay.
			backoff := 125 * time.Millisecond << (attempt - 1)
			delay := time.Until(lastRename.Add(backoff))
			if reserved {
				// Skip an intermediate probe if another conflict would
				// consume the final slot.
				elapsed := time.Since(rollbackStart)
				if max(elapsed, offset)+conflictCalls*roundTrip > lastProbe {
					offset = lastProbe
				}
				delay = offset - elapsed
			}
			select {
			case <-repair.Done():
				return old, op.pending("cannot restore the previous container name")
			case <-time.After(delay):
			}
			if op.creationID != "" && op.newID == "" {
				if err := op.releaseReplacement(repair); err != nil {
					return old, err
				}
			}
			// An operator may have resolved the conflict during backoff.
			old, err = op.inspect(repair, id)
			if err != nil || !op.sameOriginal(old) {
				return old, op.pending("cannot verify the original container before retrying Rename")
			}
			if old.Name == name {
				return old, nil
			}
		}
		if old.Name != name+"-old" || old.State.Running {
			return old, op.pending("previous container changed while restoring its name")
		}
		if repair.Err() != nil {
			return old, op.pending("cannot restore the previous container name")
		}
		rename, done := context.WithTimeout(repair, 2*time.Second)
		lastRename = time.Now()
		renameErr := op.cli.ContainerRename(rename, id, name)
		done()
		reserved = op.creationID != "" && op.newID == "" && errdefs.IsConflict(renameErr)
		// Even a timed-out Rename may have succeeded. Use the remaining
		// bounded rollback context for this read, never for another Rename.
		old, err = op.inspect(ctx, id)
		if err != nil || !op.sameOriginal(old) {
			return old, op.pending("cannot verify the original container after Rename")
		}
		if old.Name == name {
			return old, nil
		}
	}
	return old, op.pending("cannot restore the previous container name")
}

func (op *recreateOperation) originalNetworksAttached(item container.InspectResponse) bool {
	for key, net := range op.original.NetworkSettings.Networks {
		if net.NetworkID == "" || !attached(item, key, net.NetworkID) {
			return false
		}
	}
	return true
}

func attached(item container.InspectResponse, key, id string) bool {
	if item.NetworkSettings == nil {
		return false
	}
	endpoint := item.NetworkSettings.Networks[key]
	return endpoint != nil && endpoint.NetworkID == id
}

// Repair as many attachments as possible before restarting the previous
// process. A failed call can already have taken effect. Re-read the exact ID
// before retrying; never disconnect another attachment to make room.
func (op *recreateOperation) restoreNetworks(ctx context.Context, old container.InspectResponse) (container.InspectResponse, error) {
	repair, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for range 2 {
		attempted := false
		for key, net := range op.detached {
			if repair.Err() != nil || attached(old, key, net.NetworkID) {
				continue
			}
			if old.NetworkSettings == nil || old.NetworkSettings.Networks[key] != nil {
				return old, op.pending("cannot confirm the previous network identity")
			}
			child, done := context.WithTimeout(repair, 3*time.Second)
			_ = op.cli.NetworkConnect(child, net.NetworkID, op.original.ID, net)
			done()
			attempted = true
		}
		if !attempted {
			break
		}
		var err error
		old, err = op.inspect(ctx, op.original.ID)
		if err != nil || old.Name != op.original.Name || !op.sameOriginal(old) {
			return old, op.pending("cannot confirm the previous container after reconnecting networks")
		}
	}
	return old, nil
}
