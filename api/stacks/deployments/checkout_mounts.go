package deployments

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	portainer "github.com/portainer/portainer/api"
	dockerclient "github.com/portainer/portainer/api/docker/client"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
)

type checkoutSnapshot struct {
	Daemon string
	// Every container ID is present, including those without bind mounts.
	Mounts map[string][]string
}

// checkoutInspector takes a fresh inventory even when deployment was cancelled.
// An orphan or stopped container can still own the directory being replaced.
func checkoutInspector(ctx context.Context, factory *dockerclient.ClientFactory, endpoint *portainer.Endpoint, host string) func() (checkoutSnapshot, error) {
	return func() (checkoutSnapshot, error) {
		if factory == nil || endpoint == nil {
			return checkoutSnapshot{}, errors.New("Docker client unavailable")
		}
		timeout := 15 * time.Second
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
		defer cancel()
		client, err := factory.CreateClient(endpoint, "", &timeout)
		if err != nil {
			return checkoutSnapshot{}, err
		}
		defer client.Close()

		info, err := client.Info(ctx)
		if err != nil {
			return checkoutSnapshot{}, err
		}
		if info.ID == "" || (host != "" && info.ID != host) {
			return checkoutSnapshot{}, errors.New("cannot verify Docker host for checkout")
		}
		containers, err := client.ContainerList(ctx, container.ListOptions{All: true})
		if err != nil {
			return checkoutSnapshot{}, err
		}
		if containers == nil {
			return checkoutSnapshot{}, errors.New("missing Docker container inventory")
		}
		mounts := make(map[string][]string, len(containers))
		for _, c := range containers {
			if _, exists := mounts[c.ID]; exists || c.ID == "" {
				return checkoutSnapshot{}, errors.New("invalid Docker container inventory")
			}
			var sources []string
			for _, m := range c.Mounts {
				if m.Type != mount.TypeBind {
					continue
				}
				if !filepath.IsAbs(m.Source) {
					return checkoutSnapshot{}, errors.New("invalid Docker bind source")
				}
				sources = append(sources, filepath.Clean(m.Source))
			}
			mounts[c.ID] = sources
		}
		return checkoutSnapshot{Daemon: info.ID, Mounts: mounts}, nil
	}
}

// owners identifies binds at or inside path before a directory is renamed.
// Docker keeps reporting the original source path after the rename.
func (s checkoutSnapshot) owners(path string) map[string][]string {
	owners := make(map[string][]string)
	if absolute, err := filepath.Abs(path); err == nil {
		path = absolute
	}
	for id, sources := range s.Mounts {
		for _, source := range sources {
			if rel, err := filepath.Rel(path, source); err == nil && filepath.IsLocal(rel) {
				owners[id] = append(owners[id], rel)
			}
		}
	}
	return owners
}
