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

type recreateOperation struct {
	cli             *client.Client
	admission       *runtimepolicy.Admission
	original        container.InspectResponse
	detached        map[string]*network.EndpointSettings
	createAttempted bool
	newID           string
	keepNew         bool
}

// A disconnect from the caller or Agent does not establish whether the
// daemon applied the last request. Bound recovery separately from that request.
func recoveryContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
}

func (op *recreateOperation) pending(reason string) error {
	if op.admission != nil {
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
	return item, nil
}

func (op *recreateOperation) start(ctx context.Context) (*container.InspectResponse, error) {
	// An operator or restart policy may have brought the original back.
	check, cancel := context.WithTimeout(ctx, 10*time.Second)
	old, err := op.inspect(check, op.original.ID)
	cancel()
	if err != nil || old.State.Running {
		return nil, errors.New("cannot confirm the previous container is stopped")
	}
	if op.admission != nil {
		if err := op.admission.VerifyReplacement(); err != nil {
			return nil, err
		}
	}
	startErr := op.cli.ContainerStart(ctx, op.newID, container.StartOptions{})
	finish, done := recoveryContext(ctx)
	defer done()
	if startErr != nil {
		// An HTTP timeout can arrive after Docker has started the new
		// container. Keep it if it is already serving and never start both.
		newItem, err := op.inspect(finish, op.newID)
		if errdefs.IsNotFound(err) || (err == nil && !newItem.State.Running) {
			return nil, fmt.Errorf("start container error: %w", startErr)
		}
		op.keepNew = true
		if err != nil {
			return nil, errors.Join(startErr, op.pending("cannot verify the replacement after Start"))
		}
		old, err = op.inspect(finish, op.original.ID)
		if !errdefs.IsNotFound(err) && (err != nil || old.State.Running) {
			return nil, op.pending("replacement is running but previous container may still be active")
		}
	}
	op.keepNew = true
	return op.complete(finish)
}

func (op *recreateOperation) complete(ctx context.Context) (*container.InspectResponse, error) {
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
	if !removed {
		// The new container is the only running instance. Let the caller
		// move resource control and webhook records to its confirmed ID.
		log.Warn().Err(op.pending("previous container is stopped but removal failed")).Msg("Recreate cleanup incomplete")
	} else if op.admission != nil {
		op.admission.CompleteReplacement()
	}
	item, _, err := op.cli.ContainerInspectWithRaw(ctx, op.newID, true)
	if err != nil || item.ContainerJSONBase == nil || item.ID != op.newID || item.Config == nil {
		return nil, errors.Join(err, op.pending("cannot read the replacement after Start"))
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
	if !op.createAttempted {
		return nil
	}
	if op.newID == "" {
		item, err := op.cli.ContainerInspect(ctx, strings.TrimPrefix(op.original.Name, "/"))
		if errdefs.IsNotFound(err) || (err == nil && item.ContainerJSONBase != nil && item.ID == op.original.ID) {
			return nil
		}
		return op.pending("cannot establish ownership of the container name after Create")
	}
	item, err := op.inspect(ctx, op.newID)
	if errdefs.IsNotFound(err) {
		return nil
	}
	if err != nil || item.State.Running {
		return op.pending("replacement may still be active")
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

func (op *recreateOperation) restore(ctx context.Context) error {
	if err := op.releaseReplacement(ctx); err != nil {
		return err
	}
	id, name := op.original.ID, op.original.Name
	old, err := op.inspect(ctx, id)
	if err != nil {
		return op.pending("cannot confirm the previous container state")
	}
	if old.Name != name {
		if old.Name != name+"-old" {
			return op.pending("previous container name changed during recreation")
		}
		if err := op.cli.ContainerRename(ctx, id, name); err != nil {
			old, err = op.inspect(ctx, id)
			if err != nil || old.Name != name {
				return op.pending("cannot restore the previous container name")
			}
		}
	}
	for key, net := range op.detached {
		if old.NetworkSettings == nil {
			return op.pending("cannot inspect the previous container networks")
		}
		if endpoint := old.NetworkSettings.Networks[key]; endpoint != nil && endpoint.NetworkID == net.NetworkID {
			continue
		}
		if err := op.cli.NetworkConnect(ctx, net.NetworkID, id, net); err != nil {
			return op.pending("cannot restore the previous container networks")
		}
	}
	if op.original.State.Running && !old.State.Running {
		if err := op.cli.ContainerStart(ctx, id, container.StartOptions{}); err != nil {
			old, err = op.inspect(ctx, id)
			if err != nil || !old.State.Running {
				return op.pending("cannot verify restart of the previous container")
			}
		}
	}
	return nil
}
