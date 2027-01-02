package portainer

import (
	"cmp"
	"errors"
	"os"
)

// RemoteBrowserImageEnvVar supplies the remote browser image while the setting is empty.
const RemoteBrowserImageEnvVar = "PORTAINER_BROWSER_IMAGE"

// EffectiveRemoteBrowserImage is the image remote browser sessions run. Remote
// browser is disabled when it is empty.
func (s *Settings) EffectiveRemoteBrowserImage() string {
	return cmp.Or(s.RemoteBrowserImage, os.Getenv(RemoteBrowserImageEnvVar))
}

// BrowserWorkerSettings defines the resource ceilings and display of one session.
type BrowserWorkerSettings struct {
	// CPU quota in millicores. 1000 millicores equals one CPU core.
	CPUMilli              int    `json:"CPUMilli" validate:"required" minimum:"100" maximum:"4000" example:"500"`
	MemoryMiB             int    `json:"MemoryMiB" validate:"required" minimum:"512" maximum:"4096" example:"768"`
	PidsLimit             int    `json:"PidsLimit" validate:"required" minimum:"128" maximum:"2048" example:"512"`
	SessionTimeoutMinutes int    `json:"SessionTimeoutMinutes" validate:"required" minimum:"1" maximum:"60" example:"10"`
	Resolution            string `json:"Resolution" validate:"required" enums:"1280x720,1366x768,1600x900,1920x1080" example:"1280x720"`
	FrameRate             int    `json:"FrameRate" validate:"required" minimum:"1" maximum:"30" example:"15"`
}

// DefaultBrowserWorkerSettings preserves the original limits on existing installs.
func DefaultBrowserWorkerSettings() BrowserWorkerSettings {
	return BrowserWorkerSettings{
		CPUMilli:              500,
		MemoryMiB:             768,
		PidsLimit:             512,
		SessionTimeoutMinutes: 10,
		Resolution:            "1280x720",
		FrameRate:             15,
	}
}

func (s *Settings) EffectiveRemoteBrowserWorker() BrowserWorkerSettings {
	if s == nil || s.RemoteBrowserWorker == nil {
		return DefaultBrowserWorkerSettings()
	}
	return *s.RemoteBrowserWorker
}

func (w BrowserWorkerSettings) Validate() error {
	switch {
	case w.CPUMilli < 100 || w.CPUMilli > 4000:
		return errors.New("browser worker CPU limit must be between 100 and 4000 millicores")
	case w.MemoryMiB < 512 || w.MemoryMiB > 4096:
		return errors.New("browser worker memory limit must be between 512 and 4096 MiB")
	case w.PidsLimit < 128 || w.PidsLimit > 2048:
		return errors.New("browser worker PID limit must be between 128 and 2048")
	case w.SessionTimeoutMinutes < 1 || w.SessionTimeoutMinutes > 60:
		return errors.New("browser session timeout must be between 1 and 60 minutes")
	case w.FrameRate < 1 || w.FrameRate > 30:
		return errors.New("browser worker frame rate must be between 1 and 30 fps")
	}
	switch w.Resolution {
	case "1280x720", "1366x768", "1600x900", "1920x1080":
		return nil
	default:
		return errors.New("unsupported browser worker resolution")
	}
}
