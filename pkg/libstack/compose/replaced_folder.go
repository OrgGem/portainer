package compose

import (
	"context"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/docker/compose/v2/pkg/api"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/client"
)

// servicesMounting returns the services that mount a file or directory of dir,
// and those that take their volumes from one of them.
func servicesMounting(project *types.Project, dir string) []string {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil
	}
	inside := func(file string) bool {
		rel, err := filepath.Rel(dir, file)
		return file != "" && err == nil && filepath.IsLocal(rel)
	}

	found := map[string]bool{}
	for name, service := range project.Services {
		for _, volume := range service.Volumes {
			switch volume.Type {
			case types.VolumeTypeBind:
				found[name] = found[name] || inside(volume.Source)
			case types.VolumeTypeVolume:
				// A local volume can bind a directory by its driver options.
				found[name] = found[name] || inside(project.Volumes[volume.Source].DriverOpts["device"])
			}
		}
		for _, config := range service.Configs {
			found[name] = found[name] || inside(project.Configs[config.Source].File)
		}
		for _, secret := range service.Secrets {
			found[name] = found[name] || inside(project.Secrets[secret.Source].File)
		}
	}

	for changed := true; changed; {
		changed = false
		for name, service := range project.Services {
			for _, from := range service.VolumesFrom {
				source, _, _ := strings.Cut(from, ":")
				if !found[name] && found[source] {
					found[name], changed = true, true
				}
			}
		}
	}

	maps.DeleteFunc(found, func(_ string, mounts bool) bool { return !mounts })
	return slices.Sorted(maps.Keys(found))
}

// recreateServices forces the named services to be recreated and leaves the
// others to Compose, unless everything is recreated already.
func recreateServices(opts *api.CreateOptions, services []string) {
	if opts.Recreate == api.RecreateForce {
		return
	}
	opts.Services = services
	opts.Recreate, opts.RecreateDependencies = api.RecreateForce, api.RecreateDiverged
	// Keep anonymous volumes, as `docker compose up` does. A service that had no
	// change of its own must not lose its data by being recreated here.
	opts.Inherit = true
}

// projectContainers returns the IDs of the containers of a Compose project. It
// still answers when the deployment context has ended.
func projectContainers(ctx context.Context, docker client.ContainerAPIClient, project string) (map[string]bool, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()

	containers, err := docker.ContainerList(ctx, container.ListOptions{
		All:     true,
		Filters: filters.NewArgs(filters.Arg("label", api.ProjectLabel+"="+project)),
	})
	if err != nil {
		return nil, err
	}

	ids := map[string]bool{}
	for _, c := range containers {
		ids[c.ID] = true
	}
	return ids, nil
}

// hasNewContainer reports whether the project has a container that is not in
// before. It assumes so when Docker cannot tell.
func hasNewContainer(ctx context.Context, docker client.ContainerAPIClient, project string, before map[string]bool) bool {
	after, err := projectContainers(ctx, docker, project)
	if err != nil || before == nil {
		return true
	}
	for id := range after {
		if !before[id] {
			return true
		}
	}
	return false
}
