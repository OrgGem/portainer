package settings

import (
	"strconv"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/audit"
	"github.com/portainer/portainer/api/audit/trace"
)

// Never retain or serialize the Settings object. It can contain credentials,
// provider URLs, certificates and other private configuration.
type policySnapshot struct {
	runtime portainer.RuntimeResourcePolicy
	build   portainer.ComposeBuildPolicy
	deploy  portainer.DeploymentPolicy
	auth    int
	browser string
	syncMB  int
	worker  portainer.BrowserWorkerSettings
}

func policies(s *portainer.Settings) policySnapshot {
	return policySnapshot{
		runtime: s.EffectiveRuntimeResourcePolicy(),
		build:   s.EffectiveComposeBuildPolicy(),
		deploy:  s.EffectiveDeploymentPolicy(),
		auth:    int(s.AuthenticationMethod),
		browser: s.RemoteBrowserImage,
		worker:  s.EffectiveRemoteBrowserWorker(),
		syncMB:  s.EffectiveImageSyncBandwidthMBps(),
	}
}

func (e policySnapshot) compare(event *audit.Event, next policySnapshot) {
	trace.ChangeInt(event, "authenticationMethod", e.auth, next.auth)
	trace.Change(event, "remoteBrowserImage", e.browser, next.browser)
	trace.ChangeInt(event, "imageSyncBandwidthMBps", e.syncMB, next.syncMB)
	trace.ChangeInt(event, "browserCPUMilli", e.worker.CPUMilli, next.worker.CPUMilli)
	trace.ChangeInt(event, "browserMemoryMiB", e.worker.MemoryMiB, next.worker.MemoryMiB)
	trace.ChangeInt(event, "browserPidsLimit", e.worker.PidsLimit, next.worker.PidsLimit)
	trace.ChangeInt(event, "browserSessionTimeoutMinutes", e.worker.SessionTimeoutMinutes, next.worker.SessionTimeoutMinutes)
	trace.Change(event, "browserResolution", e.worker.Resolution, next.worker.Resolution)
	trace.ChangeInt(event, "browserFrameRate", e.worker.FrameRate, next.worker.FrameRate)
	trace.Change(event, "runtimeEnabled", strconv.FormatBool(e.runtime.Enabled), strconv.FormatBool(next.runtime.Enabled))
	trace.ChangeInt(event, "hostCPUPercent", e.runtime.HostCPUPercent, next.runtime.HostCPUPercent)
	trace.ChangeInt(event, "hostMemoryPercent", e.runtime.HostMemoryPercent, next.runtime.HostMemoryPercent)
	trace.ChangeInt(event, "containerCPUPercent", e.runtime.CPUPercent, next.runtime.CPUPercent)
	trace.ChangeInt(event, "containerMemoryPercent", e.runtime.MemoryPercent, next.runtime.MemoryPercent)
	trace.ChangeInt(event, "hostDiskMiB", e.runtime.HostDiskMiB, next.runtime.HostDiskMiB)
	trace.ChangeInt(event, "containerDiskMiB", e.runtime.DiskLimitMiB, next.runtime.DiskLimitMiB)
	trace.ChangeInt(event, "logSizeMiB", e.runtime.LogSizeMiB, next.runtime.LogSizeMiB)
	trace.Change(event, "legacyBuild", strconv.FormatBool(e.build.UseLegacyBuild), strconv.FormatBool(next.build.UseLegacyBuild))
	trace.ChangeInt(event, "buildCPUPercent", e.build.CPUPercent, next.build.CPUPercent)
	trace.ChangeInt(event, "buildMemoryPercent", e.build.MemoryPercent, next.build.MemoryPercent)
	trace.Change(event, "buildMemoryBasis", string(e.build.MemoryBasis), string(next.build.MemoryBasis))
	trace.ChangeInt(event, "maxConcurrentBuilds", e.build.MaxConcurrentBuilds, next.build.MaxConcurrentBuilds)
	trace.Change(event, "deploymentEnabled", strconv.FormatBool(e.deploy.Enabled), strconv.FormatBool(next.deploy.Enabled))
	trace.ChangeInt(event, "maxConcurrentDeployments", e.deploy.MaxConcurrentDeployments, next.deploy.MaxConcurrentDeployments)
	trace.ChangeInt(event, "deploymentCooldownSeconds", e.deploy.CooldownSeconds, next.deploy.CooldownSeconds)
}
