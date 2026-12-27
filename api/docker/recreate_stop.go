package docker

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
)

// Keep the inspected source separate from the planned replacement. Pulling an
// image and applying policy can change the latter's host limits, image, labels
// and process snapshot before we have sent a single mutation to Docker.
func recreateInput(src container.InspectResponse) container.InspectResponse {
	base, host, config := *src.ContainerJSONBase, *src.HostConfig, *src.Config
	base.HostConfig = &host
	config.Labels = maps.Clone(config.Labels)
	src.ContainerJSONBase, src.Config = &base, &config
	return src
}

// Perform this read after admission and its journal write. Even without an
// active resource policy a pull can outlive a restart, rename or network change.
func (op *recreateOperation) beforeStop(ctx context.Context) error {
	source := op.original
	if err := op.admission.VerifyBeforeStop(source.State.StartedAt); err != nil {
		return err
	}
	check, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// The rollback inspector rejects unstable states without exposing them.
	// Here the operator needs guidance for the latest verified state.
	current, err := op.cli.ContainerInspect(check, source.ID)
	if err != nil {
		return fmt.Errorf("cannot verify original container before Stop: %w", err)
	}
	if current.ContainerJSONBase == nil || current.ID != source.ID || current.State == nil {
		return errors.New("cannot verify original container identity or state before Stop")
	}
	switch state := current.State; {
	case state.Dead || state.Status == container.StateDead:
		return errors.New("container is dead. Aborted before Stop. Check the Docker daemon for cleanup errors")
	case state.Restarting || state.Status == container.StateRestarting:
		return errors.New("container is restarting. Aborted before Stop. Stop the container before retrying Recreate")
	case state.Paused || state.Status == container.StatePaused:
		return errors.New("container is paused. Aborted before Stop. Resume the container before retrying Recreate")
	}
	if current.Name != source.Name || current.State.Running != source.State.Running ||
		source.State.Dead || source.State.Restarting || source.State.Paused || current.State.Status != source.State.Status ||
		current.State.StartedAt != source.State.StartedAt || current.State.FinishedAt != source.State.FinishedAt ||
		current.State.Pid != source.State.Pid || current.RestartCount != source.RestartCount ||
		current.Config == nil || !maps.Equal(current.Config.Labels, source.Config.Labels) ||
		!sameRecreateLimits(current.HostConfig, source.HostConfig) ||
		current.NetworkSettings == nil || !reflect.DeepEqual(current.NetworkSettings.Networks, source.NetworkSettings.Networks) {
		return errors.New("original container changed before Stop. Refresh the container and retry Recreate")
	}
	if err := op.admission.VerifyStopReady(); err != nil {
		return err
	}
	return check.Err()
}

// Stop and Inspect are separate Docker calls. A restart can also land between
// them. Record the stopped generation only after a successful Stop and a new
// read of the same ID, name and limits, before renaming or detaching networks.
func (op *recreateOperation) confirmStop(ctx context.Context) error {
	check, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	old, err := op.inspect(check, op.original.ID)
	if err != nil {
		return fmt.Errorf("cannot verify original container after Stop: %w", err)
	}
	if old.State.Running || old.Name != op.original.Name || !sameRecreateLimits(old.HostConfig, op.original.HostConfig) {
		return errors.New("original container changed during Stop")
	}
	// Preserve whether the source was running. That determines whether to
	// restart on rollback, independent of the stopped generation's timestamp.
	op.original.State.StartedAt = old.State.StartedAt
	return nil
}

// The original may receive a concurrent Docker update during rollback. Never
// start it under limits different from the source the admission covered.
func (op *recreateOperation) sameOriginal(item container.InspectResponse) bool {
	return item.State.StartedAt == op.original.State.StartedAt &&
		sameRecreateLimits(item.HostConfig, op.original.HostConfig)
}

// Docker builds legacy Links and default Ulimits from maps on each Inspect.
// Their ordering can change across Stop or Rename without any resource change.
// Compare only configuration relevant to the admission and restart decision.
func sameRecreateLimits(a, b *container.HostConfig) bool {
	if a == nil || b == nil {
		return false
	}
	ar, br := a.Resources, b.Resources
	ar.Ulimits, br.Ulimits = nil, nil
	return reflect.DeepEqual(ar, br) && maps.Equal(a.StorageOpt, b.StorageOpt) &&
		reflect.DeepEqual(a.LogConfig, b.LogConfig) && a.RestartPolicy == b.RestartPolicy &&
		a.NetworkMode == b.NetworkMode && a.AutoRemove == b.AutoRemove
}

// Compare effective CFS quotas, including Docker's default CPU period.
// Docker may also populate MemorySwap when the user did not specify it.
func sameReservation(current, planned *container.HostConfig) bool {
	if current == nil || planned == nil || current.Memory != planned.Memory ||
		(planned.MemorySwap != 0 && current.MemorySwap != planned.MemorySwap) {
		return false
	}
	want, err := runtimepolicy.CPUCeiling(planned.NanoCPUs, planned.CPUQuota, planned.CPUPeriod)
	if err != nil {
		return false
	}
	got, err := runtimepolicy.CPUCeiling(current.NanoCPUs, current.CPUQuota, current.CPUPeriod)
	return err == nil && got == want
}
