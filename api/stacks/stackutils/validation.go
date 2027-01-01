package stackutils

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker"
	"github.com/portainer/portainer/api/docker/consts"
	"github.com/portainer/portainer/api/filesystem"
	"github.com/portainer/portainer/pkg/libhttp/ssrf"

	composeloader "github.com/compose-spec/compose-go/v2/loader"
	composetypes "github.com/compose-spec/compose-go/v2/types"
	cerrdefs "github.com/containerd/errdefs"
	dockerclient "github.com/docker/docker/client"
	"github.com/pkg/errors"
)

const allProfilesWildcard = "*"

type StackFileValidationConfig struct {
	Content []byte
	// Overrides are the other Compose files of the stack, merged over Content.
	Overrides        [][]byte
	SecuritySettings *portainer.EndpointSecuritySettings
	Env              map[string]string
	WorkingDir       string
	ProjectPath      string
	StackName        string
	DockerClient     *dockerclient.Client
	NetworkAccess    *NetworkAccess
	// GeneratedEnvFile is set when the deployment rewrites stack.env, after
	// this validation.
	GeneratedEnvFile bool
}

// IsValidStackFile refuses Compose files that ask for more than the security
// settings allow. It loads them together, as compose-go deploys them.
func IsValidStackFile(ctx context.Context, config StackFileValidationConfig) error {
	config = scopeValidation(config)
	restricted := !config.SecuritySettings.AllowBindMountsForRegularUsers

	composeConfigDetails := composetypes.ConfigDetails{
		Environment: config.Env,
		WorkingDir:  config.WorkingDir,
	}
	for _, content := range append([][]byte{config.Content}, config.Overrides...) {
		composeConfigDetails.ConfigFiles = append(composeConfigDetails.ConfigFiles, composetypes.ConfigFile{Content: content})
	}

	setProjectName := func(o *composeloader.Options) {
		o.SetProjectName(config.StackName, config.StackName != "")
	}

	// The deployer activates profiles from COMPOSE_PROFILES in the stack env,
	// so every service has to be validated regardless of its profile.
	allProfiles := composeloader.WithProfiles([]string{allProfilesWildcard})

	loadOptions := []func(*composeloader.Options){
		composeloader.WithSkipValidation,
		allProfiles,
		setProjectName,
	}
	// `extends` and `include` read other files while loading. That matters to a
	// restricted user who cannot bind mount, or whose stack.env is rewritten
	// after this validation.
	if restricted || (config.GeneratedEnvFile && !allowsEverything(config.SecuritySettings)) {
		loadOptions = append(loadOptions, guardReferences(config))
	}

	if restricted {
		dict, err := loadGuarded(func() (map[string]any, error) {
			return composeloader.LoadModelWithContext(ctx, composeConfigDetails, loadOptions...)
		})
		if err != nil {
			return err
		}

		if err := checkEnvAndLabelFileSources(dict, config.ProjectPath); err != nil {
			return err
		}
	}

	composeConfig, err := loadGuarded(func() (*composetypes.Project, error) {
		return composeloader.LoadWithContext(ctx, composeConfigDetails, loadOptions...)
	})
	if err != nil {
		return err
	}

	return checkProject(ctx, composeConfig, config)
}

// scopeValidation applies the limits of a user who is restricted to a domain.
func scopeValidation(config StackFileValidationConfig) StackFileValidationConfig {
	if config.NetworkAccess != nil && config.NetworkAccess.DomainAccess != nil {
		config.SecuritySettings = &portainer.EndpointSecuritySettings{}
		access := *config.NetworkAccess
		access.Project = config.StackName
		config.NetworkAccess = &access
	}
	return config
}

// checkProject applies the security settings to a loaded Compose model.
func checkProject(ctx context.Context, composeConfig *composetypes.Project, config StackFileValidationConfig) error {
	if !config.SecuritySettings.AllowBindMountsForRegularUsers {
		for volumeKey, volumeConfig := range composeConfig.Volumes {
			if config.NetworkAccess != nil && config.NetworkAccess.DomainAccess != nil {
				if bool(volumeConfig.External) || config.StackName == "" || volumeConfig.Name != config.StackName+"_"+volumeKey ||
					docker.IsManagedLogCollectorVolume(volumeConfig.Name) || (volumeConfig.Driver != "" && volumeConfig.Driver != "local") || len(volumeConfig.DriverOpts) > 0 {
					return errors.New("scoped deployments can only use project-local volumes")
				}
			}
			if docker.IsBindMount(docker.MountDescriptor{Driver: volumeConfig.Driver, DriverOpts: volumeConfig.DriverOpts}) {
				return fmt.Errorf("volume %q: bind-mount disabled for non administrator users", volumeKey)
			}

			if config.DockerClient == nil {
				return fmt.Errorf("volume %q: unable to verify bind-mount status without a Docker client", volumeKey)
			}

			isBind, err := docker.InspectVolumeIsBindMount(ctx, config.DockerClient, volumeConfig.Name)
			if err != nil {
				return err
			}

			if isBind {
				return fmt.Errorf("volume %q: bind-mount disabled for non administrator users", volumeKey)
			}

			if config.NetworkAccess != nil && config.NetworkAccess.DomainAccess != nil {
				if err := checkVolumeOwner(ctx, config.DockerClient, volumeConfig.Name, config.StackName); err != nil {
					return fmt.Errorf("volume %q: %w", volumeKey, err)
				}
			}
		}

		for name, configObj := range composeConfig.Configs {
			if err := checkFileObjectSource("config", name, configObj.File, config.ProjectPath); err != nil {
				return err
			}
		}

		for name, secret := range composeConfig.Secrets {
			if err := checkFileObjectSource("secret", name, secret.File, config.ProjectPath); err != nil {
				return err
			}
		}
	}

	if config.NetworkAccess != nil && config.NetworkAccess.DomainAccess != nil {
		for key, n := range composeConfig.Networks {
			if n.External {
				continue
			}
			if n.Name != config.StackName+"_"+key || (n.Driver != "" && n.Driver != "bridge") || len(n.DriverOpts) > 0 {
				return errors.New("only project-local bridge networks or authorized external networks are supported")
			}
		}
	}
	for _, service := range composeConfig.Services {
		if config.NetworkAccess != nil && config.NetworkAccess.DomainAccess != nil {
			for _, mode := range []string{service.NetworkMode, service.Pid, service.Ipc, service.Uts, service.Cgroup} {
				if mode == "host" || strings.HasPrefix(mode, "container:") {
					return errors.New("host and external container namespaces are restricted")
				}
			}
			if service.CgroupParent != "" || service.Runtime != "" || service.Build != nil {
				return errors.New("custom runtimes, cgroups and image builds require an administrator")
			}
		}
		if service.Provider != nil {
			return fmt.Errorf("service %q: provider services are not supported", service.Name)
		}

		if !config.SecuritySettings.AllowBindMountsForRegularUsers {
			if len(service.VolumesFrom) > 0 || service.UseAPISocket {
				return errors.New("bind-mount disabled for non administrator users")
			}

			for _, volume := range service.Volumes {
				if docker.IsBindMount(docker.MountDescriptor{Type: volume.Type}) {
					return errors.New("bind-mount disabled for non administrator users")
				}
			}

			if service.Build != nil {
				if err := checkBuildContextSource(service.Name, service.Build.Context, config.ProjectPath); err != nil {
					return err
				}

				if err := checkDockerfileSource(service.Name, service.Build.Context, service.Build.Dockerfile, config.ProjectPath); err != nil {
					return err
				}

				for name, buildContext := range service.Build.AdditionalContexts {
					if err := checkBuildContextSource(service.Name+"."+name, buildContext, config.ProjectPath); err != nil {
						return err
					}
				}

				for _, sshKey := range service.Build.SSH {
					if err := checkFileObjectSource("build ssh", service.Name+"."+sshKey.ID, sshKey.Path, config.ProjectPath); err != nil {
						return err
					}
				}
			}

			if service.Develop != nil {
				for _, trigger := range service.Develop.Watch {
					if err := checkFileObjectSource("develop watch", service.Name, trigger.Path, config.ProjectPath); err != nil {
						return err
					}
				}
			}
		}

		if !config.SecuritySettings.AllowPrivilegedModeForRegularUsers && (service.Privileged || hasPrivilegedHook(service)) {
			return errors.New("privileged mode disabled for non administrator users")
		}

		if !config.SecuritySettings.AllowHostNamespaceForRegularUsers && service.Pid == "host" {
			return errors.New("pid host disabled for non administrator users")
		}

		if !config.SecuritySettings.AllowDeviceMappingForRegularUsers && requestsHostDevices(service) {
			return errors.New("device mapping disabled for non administrator users")
		}

		if !config.SecuritySettings.AllowSysctlSettingForRegularUsers && len(service.Sysctls) > 0 {
			return errors.New("sysctl setting disabled for non administrator users")
		}

		if !config.SecuritySettings.AllowSecurityOptForRegularUsers && len(service.SecurityOpt) > 0 {
			return errors.New("security-opt setting disabled for non administrator users")
		}

		if !config.SecuritySettings.AllowContainerCapabilitiesForRegularUsers && (len(service.CapAdd) > 0 || len(service.CapDrop) > 0) {
			return errors.New("container capabilities disabled for non administrator users")
		}
	}

	return authorizeStackNetworks(ctx, composeConfig, config)
}

// checkVolumeOwner refuses an existing volume that this project did not create.
// Its name alone proves nothing: stack "app" with volume "db_data" and stack
// "app_db" with volume "data" both resolve to "app_db_data", and Compose mounts
// whatever already has that name.
func checkVolumeOwner(ctx context.Context, client *dockerclient.Client, name, project string) error {
	existing, err := client.VolumeInspect(ctx, name)
	if cerrdefs.IsNotFound(err) {
		// Compose creates it, labelled with this project.
		return nil
	}
	if err != nil {
		return err
	}
	if existing.Labels[consts.ComposeStackNameLabel] != project {
		return fmt.Errorf("%q already exists and does not belong to this stack", name)
	}

	return nil
}

// hasPrivilegedHook reports whether a lifecycle hook, which Compose runs as an
// exec in the service container, asks for privileges.
func hasPrivilegedHook(service composetypes.ServiceConfig) bool {
	return slices.ContainsFunc(slices.Concat(service.PostStart, service.PreStop), func(hook composetypes.ServiceHook) bool {
		return hook.Privileged
	})
}

func requestsHostDevices(service composetypes.ServiceConfig) bool {
	if len(service.Devices) > 0 || len(service.DeviceCgroupRules) > 0 || len(service.Gpus) > 0 {
		return true
	}

	return service.Deploy != nil && service.Deploy.Resources.Reservations != nil && len(service.Deploy.Resources.Reservations.Devices) > 0
}

func authorizeStackNetworks(ctx context.Context, project *composetypes.Project, config StackFileValidationConfig) error {
	if config.NetworkAccess != nil && config.NetworkAccess.Unrestricted {
		return nil
	}

	var existingNetworks, stackNetworks []string

	for _, net := range project.Networks {
		if net.External {
			existingNetworks = append(existingNetworks, net.Name)

			continue
		}

		stackNetworks = append(stackNetworks, net.Name)
	}

	for _, service := range project.Services {
		existingNetworks = append(existingNetworks, service.NetworkMode)

		if service.Build != nil {
			existingNetworks = append(existingNetworks, service.Build.Network)
		}
	}

	existingNetworks = ReferencedNetworkNames(existingNetworks)
	stackNetworks = ReferencedNetworkNames(stackNetworks)

	if len(existingNetworks) == 0 && len(stackNetworks) == 0 {
		return nil
	}

	if config.NetworkAccess == nil {
		return errors.New("unable to verify network access without network access information")
	}

	if config.DockerClient == nil {
		return errors.New("unable to verify network access without a Docker client")
	}

	if err := config.NetworkAccess.AuthorizeNetworks(ctx, config.DockerClient, existingNetworks, false); err != nil {
		return err
	}

	return config.NetworkAccess.AuthorizeNetworks(ctx, config.DockerClient, stackNetworks, true)
}

func checkBuildContextSource(name, buildContext, projectPath string) error {
	if !filepath.IsAbs(buildContext) {
		return nil
	}

	return checkFileObjectSource("build context", name, buildContext, projectPath)
}

func checkDockerfileSource(name, buildContext, dockerfile, projectPath string) error {
	if dockerfile == "" {
		return nil
	}

	if !filepath.IsAbs(dockerfile) {
		if !filepath.IsAbs(buildContext) {
			return nil
		}

		// filesystem.JoinPaths would jail the result inside buildContext, hiding a real
		// escape instead of catching it: Docker resolves a relative dockerfile the same
		// unjailed way at build time, so this join must mirror that to detect it.
		dockerfile = filepath.Join(buildContext, dockerfile) //nolint:forbidigo
	}

	return checkFileObjectSource("build dockerfile", name, dockerfile, projectPath)
}

func checkEnvAndLabelFileSources(dict map[string]any, projectPath string) error {
	services, _ := dict["services"].(map[string]any)

	for name, s := range services {
		service, ok := s.(map[string]any)
		if !ok {
			continue
		}

		for _, entry := range toAnySlice(service["env_file"]) {
			entryMap, ok := entry.(map[string]any)
			if !ok {
				continue
			}

			path, _ := entryMap["path"].(string)
			if err := checkFileObjectSource("env_file", name, path, projectPath); err != nil {
				return err
			}
		}

		for _, entry := range toAnySlice(service["label_file"]) {
			path, _ := entry.(string)
			if err := checkFileObjectSource("label_file", name, path, projectPath); err != nil {
				return err
			}
		}
	}

	return nil
}

func toAnySlice(v any) []any {
	s, _ := v.([]any)
	return s
}

// generatedEnvFile is rewritten from the stack variables at deployment, after
// validation, so nothing may take Compose definitions from it.
const generatedEnvFile = "stack.env"

// refusedReference carries an error out of a loader listener, which cannot
// return one.
type refusedReference struct{ err error }

// guardReferences refuses `extends` and `include` as the loader reaches them,
// before it reads anything. Listening to the loader, not parsing the files again,
// means the path checked is the one it opens, after !reset, merges, variables and
// "~".
func guardReferences(config StackFileValidationConfig) func(*composeloader.Options) {
	return func(o *composeloader.Options) {
		o.Listeners = append(o.Listeners, func(event string, metadata map[string]any) {
			var err error
			switch event {
			case "include":
				err = errors.New("include is disabled for non administrator users")
				if config.SecuritySettings.AllowBindMountsForRegularUsers {
					err = errors.New("include cannot be combined with stack variables for non administrator users")
				}
			case "extends":
				if file, ok := metadata["file"].(string); ok && file != "" {
					err = checkExtendsSource(file, config)
				}
			}
			if err != nil {
				panic(refusedReference{err})
			}
		})
	}
}

// loadGuarded returns what guardReferences refused as an error of load.
func loadGuarded[T any](load func() (T, error)) (result T, err error) {
	defer func() {
		switch r := recover().(type) {
		case nil:
		case refusedReference:
			err = r.err
		default:
			panic(r)
		}
	}()
	return load()
}

// checkExtendsSource takes the reference as the loader is about to resolve it,
// relative to the working directory.
func checkExtendsSource(name string, config StackFileValidationConfig) error {
	file := name
	if !filepath.IsAbs(file) {
		// Not filesystem.JoinPaths, which would hide a reference that leaves the project.
		file = filepath.Join(config.WorkingDir, file) //nolint:forbidigo
	}
	resolved, err := filepath.EvalSymlinks(file)
	if err != nil {
		resolved = file
	}
	if isGeneratedEnvFile(file) || isGeneratedEnvFile(resolved) {
		return fmt.Errorf("include/extends %q: %s is written at deployment and cannot be extended", name, generatedEnvFile)
	}

	if config.SecuritySettings.AllowBindMountsForRegularUsers {
		return nil
	}
	if err := checkFileObjectSource("include/extends", name, file, config.ProjectPath); err != nil {
		return err
	}
	if err != nil {
		// The file does not exist, the loader reports it.
		return nil
	}
	root, err := filepath.EvalSymlinks(config.ProjectPath)
	if err != nil {
		return err
	}
	return checkFileObjectSource("include/extends", name, resolved, root)
}

// allowsEverything reports whether the settings restrict nothing that a Compose
// file can ask for.
func allowsEverything(s *portainer.EndpointSecuritySettings) bool {
	return s.AllowBindMountsForRegularUsers && s.AllowPrivilegedModeForRegularUsers && s.AllowHostNamespaceForRegularUsers &&
		s.AllowDeviceMappingForRegularUsers && s.AllowSysctlSettingForRegularUsers && s.AllowSecurityOptForRegularUsers &&
		s.AllowContainerCapabilitiesForRegularUsers
}

func isGeneratedEnvFile(file string) bool {
	return strings.EqualFold(filepath.Base(file), generatedEnvFile)
}

func checkFileObjectSource(kind, name, file, projectPath string) error {
	if file == "" {
		return nil
	}

	if projectPath == "" {
		return fmt.Errorf("%s %q: reading a file from the host is disabled for non administrator users", kind, name)
	}

	rel, err := filepath.Rel(filepath.Clean(projectPath), filepath.Clean(file))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("%s %q: reading a file from the host is disabled for non administrator users", kind, name)
	}

	return nil
}

// ValidateComposeURLs parses each stack file and checks that every external URL
// (build contexts and image registry hostnames) is permitted by the active SSRF
// policy. It is a no-op when SSRF protection is disabled.
func ValidateComposeURLs(ctx context.Context, stack *portainer.Stack, fileService portainer.FileService) error {
	if !ssrf.IsEnabled() {
		return nil
	}

	project, err := loadStackProject(ctx, stack, fileService)
	if err != nil {
		return err
	}

	if err := checkProjectURLs(ctx, project); err != nil {
		return errors.Wrap(err, "stack file contains a URL blocked by the SSRF policy")
	}

	return nil
}

// loadStackProject loads the files of a stack as its deployment does.
func loadStackProject(ctx context.Context, stack *portainer.Stack, fileService portainer.FileService) (*composetypes.Project, error) {
	if stack.Type == portainer.DockerSwarmStack {
		return loadSwarmProject(stack, nil)
	}

	env, err := BuildEnvMap(stack)
	if err != nil {
		return nil, errors.Wrap(err, "failed to build stack environment variables")
	}

	contents, err := stackContents(stack, fileService)
	if err != nil {
		return nil, err
	}

	return loadComposeForURLs(ctx, contents, env, filesystem.JoinPaths(stack.ProjectPath, path.Dir(stack.EntryPoint)))
}

func stackContents(stack *portainer.Stack, fileService portainer.FileService) ([][]byte, error) {
	var contents [][]byte
	for _, file := range GetStackFilePaths(stack, false) {
		content, err := fileService.GetFileContent(stack.ProjectPath, file)
		if err != nil {
			return nil, errors.Wrap(err, "failed to get stack file content")
		}
		contents = append(contents, content)
	}
	return contents, nil
}

// ValidateEdgeStackComposeContent checks that every external URL in an edge
// stack's Compose file is permitted by the active SSRF policy. It is a no-op
// when SSRF protection is disabled or the deployment type is not compose.
func ValidateEdgeStackComposeContent(ctx context.Context, deploymentType portainer.EdgeStackDeploymentType, content []byte) error {
	if !ssrf.IsEnabled() || deploymentType != portainer.EdgeStackDeploymentCompose {
		return nil
	}

	if err := checkComposeFileURLs(ctx, content, nil, ""); err != nil {
		return errors.Wrap(err, "stack file contains a URL blocked by the SSRF policy")
	}

	return nil
}

func checkComposeFileURLs(ctx context.Context, content []byte, env map[string]string, workingDir string) error {
	project, err := loadComposeForURLs(ctx, [][]byte{content}, env, workingDir)
	if err != nil {
		return err
	}
	return checkProjectURLs(ctx, project)
}

func loadComposeForURLs(ctx context.Context, contents [][]byte, env map[string]string, workingDir string) (*composetypes.Project, error) {
	details := composetypes.ConfigDetails{
		Environment: env,
		WorkingDir:  workingDir,
	}
	for _, content := range contents {
		details.ConfigFiles = append(details.ConfigFiles, composetypes.ConfigFile{Content: content})
	}

	return composeloader.LoadWithContext(
		ctx,
		details,
		composeloader.WithSkipValidation,
		composeloader.WithProfiles([]string{allProfilesWildcard}),
	)
}

func checkProjectURLs(ctx context.Context, composeConfig *composetypes.Project) error {
	for _, service := range composeConfig.Services {
		if service.Build != nil {
			buildCtx := service.Build.Context
			if strings.HasPrefix(buildCtx, "http://") || strings.HasPrefix(buildCtx, "https://") {
				if err := ssrf.CheckURL(ctx, buildCtx); err != nil {
					return fmt.Errorf("service %q: build context URL blocked: %w", service.Name, err)
				}
			}
		}

		if service.Image != "" {
			if registry := extractImageRegistry(service.Image); registry != "" {
				if err := ssrf.CheckURL(ctx, "https://"+registry); err != nil {
					return fmt.Errorf("service %q: image registry %q blocked: %w", service.Name, registry, err)
				}
			}
		}
	}

	return nil
}

// extractImageRegistry returns the registry hostname from an OCI image reference,
// or an empty string if the image resolves to Docker Hub (no explicit registry).
func extractImageRegistry(imageRef string) string {
	ref, _, _ := strings.Cut(imageRef, "@")

	first, _, hasSlash := strings.Cut(ref, "/")
	if !hasSlash {
		return ""
	}

	if strings.ContainsAny(first, ".:") || first == "localhost" {
		return first
	}

	return ""
}

func ValidateStackFiles(ctx context.Context, stack *portainer.Stack, securitySettings *portainer.EndpointSecuritySettings, fileService portainer.FileService, dockerClient *dockerclient.Client, networkAccess *NetworkAccess) error {
	env, err := BuildEnvMap(stack)
	if err != nil {
		return errors.Wrap(err, "failed to build stack environment variables")
	}

	config := StackFileValidationConfig{
		SecuritySettings: securitySettings,
		Env:              env,
		WorkingDir:       filesystem.JoinPaths(stack.ProjectPath, path.Dir(stack.EntryPoint)),
		ProjectPath:      stack.ProjectPath,
		StackName:        stack.Name,
		DockerClient:     dockerClient,
		NetworkAccess:    networkAccess,
		GeneratedEnvFile: len(stack.Env) > 0,
	}

	if stack.Type == portainer.DockerSwarmStack {
		return errors.Wrap(validateSwarmStack(ctx, stack, config), "stack config file is invalid")
	}

	for _, file := range GetStackFilePaths(stack, false) {
		if isGeneratedEnvFile(file) {
			return fmt.Errorf("stack config file is invalid: %s is written at deployment and cannot be a Compose file", generatedEnvFile)
		}
	}

	contents, err := stackContents(stack, fileService)
	if err != nil {
		return err
	}
	config.Content, config.Overrides = contents[0], contents[1:]

	return errors.Wrap(IsValidStackFile(ctx, config), "stack config file is invalid")
}
