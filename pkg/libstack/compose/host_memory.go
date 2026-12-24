package compose

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/docker/cli/cli/command"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/errdefs"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/rs/zerolog/log"
)

func stopOrphanedManagedBuilder(ctx context.Context, cli *command.DockerCli, name string) error {
	current, err := cli.Client().ContainerInspect(ctx, name)
	if err != nil {
		if errdefs.IsNotFound(err) {
			return nil
		}
		return err
	}
	if current.Config == nil || !slices.Contains(current.Config.Env, managedBuilderMarker) || current.Config.Image != managedBuildkitImage {
		return fmt.Errorf("container %s is not a managed Compose builder", name)
	}
	if current.State != nil && current.State.Running {
		if err := cli.Client().ContainerStop(ctx, name, container.StopOptions{}); err != nil {
			return err
		}
	}
	return nil
}

// readHostAvailableMemory reads MemAvailable from the target Linux Docker host's
// /proc/meminfo using a short-lived unprivileged probe container. Running through
// cli.Client() works consistently across local sockets, remote Docker daemons,
// Docker Desktop VMs, and Portainer Agent endpoints without extra host mounts.
func readHostAvailableMemory(ctx context.Context, cli *command.DockerCli) (int64, error) {
	if err := ensureManagedBuildkitImage(ctx, cli); err != nil {
		return 0, fmt.Errorf("unable to prepare host memory probe image: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	config := &container.Config{
		Image:        managedBuildkitImage,
		Env:          []string{managedBuilderMarker},
		Entrypoint:   []string{"/bin/sh", "-c"},
		Cmd:          []string{"cat /proc/meminfo"},
		AttachStdout: true,
		AttachStderr: true,
	}
	host := &container.HostConfig{NetworkMode: container.NetworkMode("none")}
	created, err := cli.Client().ContainerCreate(ctx, config, host, &network.NetworkingConfig{}, nil, "")
	if err != nil {
		return 0, fmt.Errorf("unable to create host memory inspection container: %w", err)
	}
	defer func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		if err := cli.Client().ContainerRemove(cleanupCtx, created.ID, container.RemoveOptions{Force: true, RemoveVolumes: true}); err != nil && !errdefs.IsNotFound(err) {
			log.Warn().Err(err).Str("container", created.ID).Msg("Unable to remove host memory inspection container")
		}
	}()
	attached, err := cli.Client().ContainerAttach(ctx, created.ID, container.AttachOptions{Stream: true, Stdout: true, Stderr: true})
	if err != nil {
		return 0, fmt.Errorf("unable to attach host memory inspection container: %w", err)
	}
	defer attached.Close()
	var stdout, stderr bytes.Buffer
	readDone := make(chan error, 1)
	go func() {
		_, err := stdcopy.StdCopy(&stdout, &stderr, attached.Reader)
		readDone <- err
	}()
	if err := cli.Client().ContainerStart(ctx, created.ID, container.StartOptions{}); err != nil {
		return 0, fmt.Errorf("unable to start host memory inspection container: %w", err)
	}
	statusCh, errCh := cli.Client().ContainerWait(ctx, created.ID, container.WaitConditionNotRunning)
	var status container.WaitResponse
	select {
	case err := <-errCh:
		if err != nil {
			return 0, fmt.Errorf("host memory inspection failed: %w", err)
		}
	case status = <-statusCh:
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	select {
	case err := <-readDone:
		if err != nil {
			return 0, fmt.Errorf("unable to read host memory inspection output: %w", err)
		}
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	if status.Error != nil {
		return 0, fmt.Errorf("host memory inspection failed: %s", status.Error.Message)
	}
	if status.StatusCode != 0 {
		return 0, fmt.Errorf("host memory inspection failed with exit code %d: %s", status.StatusCode, strings.TrimSpace(stderr.String()))
	}
	return parseProcMeminfoAvailable(stdout.String())
}

func parseProcMeminfoAvailable(meminfo string) (int64, error) {
	var (
		memAvailable    int64
		hasMemAvailable bool
		memTotal        int64
		hasMemTotal     bool
	)
	for _, line := range strings.Split(meminfo, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		key := strings.TrimSuffix(fields[0], ":")
		if key != "MemAvailable" && key != "MemTotal" {
			continue
		}
		bytesVal, err := parseProcMeminfoValue(key, fields[1:])
		if err != nil {
			return 0, err
		}
		if key == "MemAvailable" {
			memAvailable = bytesVal
			hasMemAvailable = true
		} else {
			memTotal = bytesVal
			hasMemTotal = true
		}
	}
	if !hasMemAvailable {
		return 0, fmt.Errorf("host /proc/meminfo does not report MemAvailable")
	}
	if memAvailable < 1 {
		return 0, fmt.Errorf("host reported no available memory")
	}
	if hasMemTotal {
		if memTotal < 1 {
			return 0, fmt.Errorf("host /proc/meminfo reported invalid MemTotal")
		}
		if memAvailable > memTotal {
			memAvailable = memTotal
		}
	}
	return memAvailable, nil
}

func parseProcMeminfoValue(key string, tokens []string) (int64, error) {
	if len(tokens) < 2 {
		return 0, fmt.Errorf("host /proc/meminfo entry %s is missing a unit", key)
	}
	raw, err := strconv.ParseInt(tokens[0], 10, 64)
	if err != nil || raw < 0 {
		return 0, fmt.Errorf("host /proc/meminfo entry %s has invalid value %q", key, tokens[0])
	}
	var multiplier int64
	switch strings.ToLower(tokens[1]) {
	case "b":
		multiplier = 1
	case "kb":
		multiplier = 1024
	case "mb":
		multiplier = 1024 * 1024
	default:
		return 0, fmt.Errorf("host /proc/meminfo entry %s has unsupported unit %q", key, tokens[1])
	}
	if raw > math.MaxInt64/multiplier {
		return 0, fmt.Errorf("host /proc/meminfo entry %s overflows 64-bit byte count", key)
	}
	return raw * multiplier, nil
}
