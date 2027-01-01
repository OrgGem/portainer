package stackutils

import (
	"context"
	"path/filepath"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/pkg/libstack/swarm"

	composetypes "github.com/compose-spec/compose-go/v2/types"
	"github.com/docker/cli/cli/compose/interpolation"
	dockerloader "github.com/docker/cli/cli/compose/loader"
	"github.com/docker/cli/cli/compose/template"
	dockercompose "github.com/docker/cli/cli/compose/types"
	"github.com/pkg/errors"
)

// A Swarm stack is deployed by the docker/cli loader. compose-go reads the same
// files differently, for one it merges every YAML document while docker/cli
// takes the first, so it could pass a file that deploys something else.

func validateSwarmStack(ctx context.Context, stack *portainer.Stack, config StackFileValidationConfig) error {
	config = scopeValidation(config)

	var checkDetails func(dockercompose.ConfigDetails) error
	if !config.SecuritySettings.AllowBindMountsForRegularUsers {
		checkDetails = func(details dockercompose.ConfigDetails) error {
			return checkSwarmEnvFiles(details, config.ProjectPath)
		}
	}

	project, err := loadSwarmProject(stack, checkDetails)
	if err != nil {
		return err
	}

	return checkProject(ctx, project, config)
}

// loadSwarmProject returns what a Swarm deployment loads, as a compose-go
// project, so that the same checks apply to it. Loading reads the env files, so
// checkDetails runs first.
func loadSwarmProject(stack *portainer.Stack, checkDetails func(dockercompose.ConfigDetails) error) (*composetypes.Project, error) {
	var env []string
	for _, pair := range stack.Env {
		env = append(env, pair.Name+"="+pair.Value)
	}

	details, err := swarm.LoadConfigDetails(GetStackFilePaths(stack, true), stack.ProjectPath, env)
	if err != nil {
		return nil, errors.Wrap(err, "failed to load compose file")
	}

	if checkDetails != nil {
		if err := checkDetails(details); err != nil {
			return nil, err
		}
	}

	config, err := dockerloader.Load(details)
	if err != nil {
		return nil, errors.Wrap(err, "failed to parse compose file")
	}

	return swarmProject(config, stack.Name), nil
}

// checkSwarmEnvFiles refuses env files outside the project, after interpolation
// as that is what the loader opens.
func checkSwarmEnvFiles(details dockercompose.ConfigDetails, projectPath string) error {
	for _, file := range details.ConfigFiles {
		dict, err := interpolation.Interpolate(file.Config, interpolation.Options{
			LookupValue: details.LookupEnv,
			Substitute:  template.Substitute,
		})
		if err != nil {
			return err
		}

		services, _ := dict["services"].(map[string]any)
		for name, s := range services {
			service, _ := s.(map[string]any)
			entries := toAnySlice(service["env_file"])
			if entry, ok := service["env_file"].(string); ok {
				entries = []any{entry}
			}

			for _, entry := range entries {
				envFile, _ := entry.(string)
				if envFile != "" && !filepath.IsAbs(envFile) {
					// Not filesystem.JoinPaths: the loader does not confine this join.
					envFile = filepath.Join(details.WorkingDir, envFile) //nolint:forbidigo
				}
				if err := checkFileObjectSource("env_file", name, envFile, projectPath); err != nil {
					return err
				}
			}
		}
	}

	return nil
}

// swarmProject copies what checkProject reads, under the names the deployment
// gives to volumes and networks.
func swarmProject(config *dockercompose.Config, stackName string) *composetypes.Project {
	project := &composetypes.Project{
		Name:     stackName,
		Services: composetypes.Services{},
		Volumes:  composetypes.Volumes{},
		Networks: composetypes.Networks{},
		Configs:  composetypes.Configs{},
		Secrets:  composetypes.Secrets{},
	}

	deployedName := func(key, name string, external bool) string {
		switch {
		case name != "":
			return name
		case external:
			return key
		}
		return stackName + "_" + key
	}

	networks := map[string]bool{}
	for key := range config.Networks {
		networks[key] = true
	}

	for _, s := range config.Services {
		service := composetypes.ServiceConfig{
			Name:         s.Name,
			Image:        s.Image,
			Privileged:   s.Privileged,
			Pid:          s.Pid,
			Ipc:          s.Ipc,
			Cgroup:       s.CgroupNSMode,
			CgroupParent: s.CgroupParent,
			NetworkMode:  s.NetworkMode,
			SecurityOpt:  s.SecurityOpt,
			Sysctls:      composetypes.Mapping(s.Sysctls),
			CapAdd:       s.CapAdd,
			CapDrop:      s.CapDrop,
		}
		for _, device := range s.Devices {
			service.Devices = append(service.Devices, composetypes.DeviceMapping{Source: device})
		}
		for _, volume := range s.Volumes {
			service.Volumes = append(service.Volumes, composetypes.ServiceVolumeConfig{Type: volume.Type, Source: volume.Source})
		}
		if s.Build.Context != "" || s.Build.Dockerfile != "" {
			service.Build = &composetypes.BuildConfig{Context: s.Build.Context, Dockerfile: s.Build.Dockerfile}
		}
		project.Services[s.Name] = service

		// A service without networks joins the default one of the stack.
		if len(s.Networks) == 0 {
			networks["default"] = true
		}
		for key := range s.Networks {
			networks[key] = true
		}
	}

	for key := range networks {
		n := config.Networks[key]
		project.Networks[key] = composetypes.NetworkConfig{
			Name:       deployedName(key, n.Name, n.External.External),
			Driver:     n.Driver,
			DriverOpts: n.DriverOpts,
			External:   composetypes.External(n.External.External),
		}
	}

	for key, v := range config.Volumes {
		project.Volumes[key] = composetypes.VolumeConfig{
			Name:       deployedName(key, v.Name, v.External.External),
			Driver:     v.Driver,
			DriverOpts: v.DriverOpts,
			External:   composetypes.External(v.External.External),
		}
	}
	for key, c := range config.Configs {
		project.Configs[key] = composetypes.ConfigObjConfig{File: c.File}
	}
	for key, s := range config.Secrets {
		project.Secrets[key] = composetypes.SecretConfig{File: s.File}
	}

	return project
}
