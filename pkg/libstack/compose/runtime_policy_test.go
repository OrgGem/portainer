package compose

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/docker/cli/cli/command"
	"github.com/docker/compose/v2/pkg/api"
	dockercompose "github.com/docker/compose/v2/pkg/compose"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/system"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/portainer/portainer/pkg/libstack"
	"github.com/stretchr/testify/require"
)

// Exercise the same Docker client and Compose model that production uses,
// capturing the final project immediately before Docker Compose creates it.
func runtimeTestDeployer(t *testing.T, existing ...container.Summary) (*ComposeDeployer, *vaultInjectionCompose, libstack.DeployOptions) {
	t.Helper()
	info := system.Info{
		ID: t.Name(), OSType: "linux", NCPU: 4, MemTotal: 8000 << 20,
		MemoryLimit: true, SwapLimit: true, CPUCfsPeriod: true, CPUCfsQuota: true,
		Driver: "overlay2", DriverStatus: [][2]string{{"Backing Filesystem", "xfs"}}, LoggingDriver: "json-file",
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("Api-Version", "1.47")
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/info"):
			_ = json.NewEncoder(w).Encode(info)
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			_ = json.NewEncoder(w).Encode(existing)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	up := &vaultInjectionCompose{}
	deployer := NewComposeDeployer()
	deployer.createComposeServiceFn = func(command.Cli, ...dockercompose.Option) api.Compose { return up }
	deployer.GetRuntimePolicy = func() (portainer.RuntimeResourcePolicy, error) {
		return portainer.RuntimeResourcePolicy{
			Enabled: true, CPUPercent: 25, MemoryPercent: 25,
			HostCPUPercent: 50, HostMemoryPercent: 50, DiskLimitMiB: 256, HostDiskMiB: 1024, LogSizeMiB: 8,
		}, nil
	}
	return deployer, up, libstack.DeployOptions{Options: libstack.Options{
		Host: "tcp://" + strings.TrimPrefix(server.URL, "http://"), ProjectName: "runtime",
	}}
}

func TestRuntimePolicyComposeLimits(t *testing.T) {
	const manifest = `services:
  api:
    image: alpine
    labels:
      team: ops
  worker:
    image: alpine
    deploy:
      replicas: 2
      resources:
        limits:
          cpus: "0.50"
          memory: 128M
          pids: 75
        reservations:
          memory: 64M
    storage_opt:
      size: 100M
    logging:
      driver: local
      options:
        max-file: "2"
        max-size: "1m"
        compress: "false"
  ignored:
    image: alpine
    profiles: [disabled]
`
	path := createFile(t, t.TempDir(), "compose.yml", manifest)
	deployer, up, opts := runtimeTestDeployer(t)
	require.NoError(t, deployer.Deploy(t.Context(), []string{path}, opts))
	require.Equal(t, []string{"api", "worker"}, up.project.ServiceNames())

	service := up.project.Services["api"]
	require.Equal(t, float32(1), service.CPUS)
	require.Equal(t, types.UnitBytes(2000<<20), service.MemLimit)
	require.Equal(t, service.MemLimit, service.MemSwapLimit)
	require.Equal(t, "268435456", service.StorageOpt["size"])
	require.Equal(t, "json-file", service.Logging.Driver)
	require.Equal(t, "8388608", service.Logging.Options["max-size"])
	require.Equal(t, "3", service.Logging.Options["max-file"])
	require.Equal(t, "ops", service.Labels["team"])
	require.NotEmpty(t, service.Labels[runtimepolicy.Label])
	require.Equal(t, "runtime", service.CustomLabels[api.ProjectLabel])

	worker := up.project.Services["worker"]
	require.Equal(t, float32(0.5), worker.CPUS)
	require.Equal(t, types.UnitBytes(128<<20), worker.MemLimit)
	require.Equal(t, types.UnitBytes(64<<20), worker.MemReservation)
	require.Equal(t, types.NanoCPUs(worker.CPUS), worker.Deploy.Resources.Limits.NanoCPUs)
	require.Equal(t, worker.MemLimit, worker.Deploy.Resources.Limits.MemoryBytes)
	require.EqualValues(t, 75, worker.Deploy.Resources.Limits.Pids)
	require.Equal(t, "104857600", worker.StorageOpt["size"])
	require.Equal(t, "local", worker.Logging.Driver)
	require.Equal(t, "2", worker.Logging.Options["max-file"])
	require.Equal(t, "1000000", worker.Logging.Options["max-size"])
	require.Equal(t, "false", worker.Logging.Options["compress"])
	contents, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, manifest, string(contents))
}

func TestRuntimePolicyComposeReplacementsAndConfigOnly(t *testing.T) {
	path := createFile(t, t.TempDir(), "compose.yml", `services:
  api:
    image: alpine
    cpu_period: 50000
    cpu_quota: 100000
    mem_limit: 4G
  worker:
    image: alpine
    deploy:
      resources:
        limits:
          cpus: "3"
          memory: 4G
`)
	// The previous worker alone consumed the host CPU budget. A full deploy
	// can replace it, but a configuration-only change to api cannot.
	worker := container.Summary{Labels: map[string]string{
		api.ProjectLabel: "runtime", api.ServiceLabel: "worker", api.OneoffLabel: "False", api.ConfigHashLabel: "hash",
		runtimepolicy.Label: "2000000000:536870912:0",
	}}
	deployer, up, opts := runtimeTestDeployer(t, worker)
	selected := opts
	selected.ConfigOnly = true
	selected.ServiceImages = map[string]string{"api": "alpine"}
	require.ErrorContains(t, deployer.Deploy(t.Context(), []string{path}, selected), "CPU budget")
	require.Nil(t, up.project)

	require.NoError(t, deployer.Deploy(t.Context(), []string{path}, opts))
	service := up.project.Services["api"]
	require.Equal(t, int64(50000), service.CPUPeriod)
	require.Equal(t, int64(50000), service.CPUQuota)
	require.Zero(t, service.CPUS)
	require.Equal(t, types.UnitBytes(2000<<20), service.MemLimit)
	limits := up.project.Services["worker"].Deploy.Resources.Limits
	require.Equal(t, types.NanoCPUs(1), limits.NanoCPUs)
	require.Equal(t, types.UnitBytes(2000<<20), limits.MemoryBytes)
}

func TestRuntimePolicyComposeReplicaCounts(t *testing.T) {
	deployer, up, opts := runtimeTestDeployer(t)
	path := createFile(t, t.TempDir(), "compose.yml", `services:
  api:
    image: alpine
    deploy:
      replicas: 3
  disabled:
    image: alpine
    scale: 0
`)
	require.ErrorContains(t, deployer.Deploy(t.Context(), []string{path}, opts), "CPU budget")
	require.Nil(t, up.project)
	opts.ConfigOnly = true
	opts.ServiceImages = map[string]string{"disabled": "alpine"}
	require.NoError(t, deployer.Deploy(t.Context(), []string{path}, opts))
	require.Equal(t, []string{"disabled"}, up.project.ServiceNames())
}

func TestRuntimePolicyComposeDisabledOrSettingsUnavailable(t *testing.T) {
	path := createFile(t, t.TempDir(), "compose.yml", "services:\n  api:\n    image: alpine\n")
	deployer, up, opts := runtimeTestDeployer(t)
	opts.Host = "tcp://127.0.0.1:1"
	deployer.GetRuntimePolicy = func() (portainer.RuntimeResourcePolicy, error) {
		return portainer.RuntimeResourcePolicy{}, errors.New("settings unavailable")
	}
	require.ErrorContains(t, deployer.Deploy(t.Context(), []string{path}, opts), "settings unavailable")
	require.Nil(t, up.project)
	skipped := opts
	skipped.SkipRuntimePolicy = true
	require.NoError(t, deployer.Deploy(t.Context(), []string{path}, skipped))
	require.NotContains(t, up.project.Services["api"].Labels, runtimepolicy.Label)
	deployer.GetRuntimePolicy = func() (portainer.RuntimeResourcePolicy, error) {
		return portainer.RuntimeResourcePolicy{}, nil
	}
	require.NoError(t, deployer.Deploy(t.Context(), []string{path}, opts))
	service := up.project.Services["api"]
	require.Zero(t, service.CPUS)
	require.Zero(t, service.MemLimit)
	require.Nil(t, service.Logging)
	require.NotContains(t, service.Labels, runtimepolicy.Label)
}

func TestRuntimePolicyComposeOrphanCredit(t *testing.T) {
	path := createFile(t, t.TempDir(), "compose.yml", `services:
  api:
    image: alpine
  hidden:
    image: alpine
    profiles: [disabled]
`)
	for _, tc := range []struct {
		name, project, service                      string
		oneOff, prune, ignore, configOnly, admitted bool
	}{
		{name: "explicit prune", project: "runtime", service: "removed", prune: true, admitted: true},
		{name: "prune disabled", project: "runtime", service: "removed"},
		{name: "ignore orphans", project: "runtime", service: "removed", prune: true, ignore: true},
		{name: "config only", project: "runtime", service: "removed", prune: true, configOnly: true},
		{name: "inactive profile", project: "runtime", service: "hidden", prune: true},
		{name: "another project", project: "other", service: "removed", prune: true},
		{name: "one-off", project: "runtime", service: "removed", prune: true, oneOff: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old := container.Summary{Labels: map[string]string{
				api.ProjectLabel: tc.project, api.ServiceLabel: tc.service, api.OneoffLabel: "False", api.ConfigHashLabel: "hash",
				runtimepolicy.Label: "2000000000:536870912:0",
			}}
			if tc.oneOff {
				old.Labels[api.OneoffLabel] = "True"
			}
			deployer, up, opts := runtimeTestDeployer(t, old)
			opts.RemoveOrphans = tc.prune
			if tc.ignore {
				opts.Env = []string{"COMPOSE_IGNORE_ORPHANS=true"}
			}
			if tc.configOnly {
				opts.ConfigOnly = true
				opts.ServiceImages = map[string]string{"api": "alpine"}
			}
			err := deployer.Deploy(t.Context(), []string{path}, opts)
			if tc.admitted {
				require.NoError(t, err)
				require.NotEmpty(t, up.project.Services["api"].Labels[runtimepolicy.Label])
			} else {
				require.ErrorContains(t, err, "CPU budget")
				require.Nil(t, up.project)
			}
		})
	}
}

func TestRuntimeGateComposeDeployAndBuild(t *testing.T) {
	path := createFile(t, t.TempDir(), "compose.yml", `services:
  api:
    image: alpine
`)
	deployer, up, opts := runtimeTestDeployer(t)
	deployer.GetRuntimePolicy = nil
	p := runtimepolicy.DefaultAdaptivePolicy()
	p.Mode = "hybrid"
	p.Rules = []runtimepolicy.Rule{{Scope: "service", Target: "runtime/api", Priority: "normal", MaxCPUPercent: 5, MaxMemoryPercent: 4}}
	runtimepolicy.SetGate(t.Name(), p, time.Now(), "critical", 7000)
	t.Cleanup(func() { runtimepolicy.RemoveGate(t.Name()) })
	require.ErrorContains(t, deployer.Deploy(t.Context(), []string{path}, opts), "critical")
	require.Nil(t, up.project)

	runtimepolicy.SetGate(t.Name(), p, time.Now(), "normal", 7000)
	require.NoError(t, deployer.Deploy(t.Context(), []string{path}, opts))
	service := up.project.Services["api"]
	require.InDelta(t, 0.2, float64(service.CPUS), 0.00001)
	require.EqualValues(t, 320<<20, service.MemLimit)
	require.NotEmpty(t, service.Labels[runtimepolicy.Label])
	// A GitOps Compose project must not smuggle in an implicit legacy build.
	deployer.GetBuildPolicy = func() (portainer.ComposeBuildPolicy, error) {
		return portainer.ComposeBuildPolicy{UseLegacyBuild: true}, nil
	}
	buildPath := createFile(t, t.TempDir(), "compose.yml", `services:
  api:
    build: .
`)
	require.ErrorContains(t, deployer.Deploy(t.Context(), []string{buildPath}, opts), "managed Compose builder")
}

type runtimeLeaseProbe struct {
	api.Compose
	check func()
}

func (m *runtimeLeaseProbe) Up(context.Context, *types.Project, api.UpOptions) error {
	m.check()
	return errors.New("simulated partial deployment")
}

func TestRuntimeDeploymentReleasesLockBeforeUp(t *testing.T) {
	prev := func(id string) container.Summary {
		return container.Summary{ID: id, State: "running", Labels: map[string]string{
			api.ProjectLabel: "runtime", api.ServiceLabel: "api", api.OneoffLabel: "False", api.ConfigHashLabel: "same",
			runtimepolicy.Label: "1000000000:2097152000:268435456",
		}}
	}
	current := []container.Summary{prev("first"), prev("second")}
	deployer, _, opts := runtimeTestDeployer(t, current...)
	path := createFile(t, t.TempDir(), "compose.yaml", `services:
  api:
    image: alpine
    deploy:
      replicas: 2
`)
	id := t.Name()
	p := runtimepolicy.DefaultAdaptivePolicy()
	p.Mode = "hybrid"
	when := time.Now()
	runtimepolicy.SetGate(id, p, when, "normal", 4500)
	t.Cleanup(func() { runtimepolicy.RemoveGate(id) })
	checked := false
	deployer.createComposeServiceFn = func(command.Cli, ...dockercompose.Option) api.Compose {
		return &runtimeLeaseProbe{check: func() {
			release, locked := runtimepolicy.TryLockHost(id)
			require.True(t, locked)
			defer release()
			cpu, memory := runtimepolicy.PendingDeployments(id)
			require.EqualValues(t, 2000000000, cpu)
			require.EqualValues(t, 4000<<20, memory)
			require.Zero(t, runtimepolicy.PendingMemory(id, when))
			cpu, memory = runtimepolicy.PendingDeployments(id, current)
			require.Zero(t, cpu)
			require.Zero(t, memory)
			checked = true
		}}
	}
	err := deployer.Deploy(t.Context(), []string{path}, opts)
	require.ErrorContains(t, err, "simulated partial deployment")
	require.True(t, checked)
	cpu, memory := runtimepolicy.PendingDeployments(id)
	require.Zero(t, cpu)
	require.Zero(t, memory)
	require.Zero(t, runtimepolicy.PendingMemory(id, when))
}
