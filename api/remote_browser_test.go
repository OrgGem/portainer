package portainer

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEffectiveRemoteBrowserImage(t *testing.T) {
	t.Setenv(RemoteBrowserImageEnvVar, "")
	require.Empty(t, (&Settings{}).EffectiveRemoteBrowserImage())

	t.Setenv(RemoteBrowserImageEnvVar, "from-env")
	require.Equal(t, "from-env", (&Settings{}).EffectiveRemoteBrowserImage())
	require.Equal(t, "from-ui", (&Settings{RemoteBrowserImage: "from-ui"}).EffectiveRemoteBrowserImage())
}

func TestEffectiveRemoteBrowserWorker(t *testing.T) {
	defaults := BrowserWorkerSettings{
		CPUMilli: 500, MemoryMiB: 768, PidsLimit: 512,
		SessionTimeoutMinutes: 10, Resolution: "1280x720", FrameRate: 15,
	}
	require.Equal(t, defaults, (&Settings{}).EffectiveRemoteBrowserWorker())
	require.NoError(t, defaults.Validate())

	worker := defaults
	worker.FrameRate = 5
	s := &Settings{RemoteBrowserWorker: &worker}
	snapshot := s.EffectiveRemoteBrowserWorker()
	require.Equal(t, worker, snapshot)

	// A session keeps its own snapshot. Corrupt settings remain detectable.
	worker.MemoryMiB = 0
	require.Error(t, s.EffectiveRemoteBrowserWorker().Validate())
	require.Equal(t, defaults.MemoryMiB, snapshot.MemoryMiB)
}

func TestBrowserWorkerSettingsValidate(t *testing.T) {
	minimum := BrowserWorkerSettings{
		CPUMilli: 100, MemoryMiB: 512, PidsLimit: 128,
		SessionTimeoutMinutes: 1, Resolution: "1366x768", FrameRate: 1,
	}
	maximum := BrowserWorkerSettings{
		CPUMilli: 4000, MemoryMiB: 4096, PidsLimit: 2048,
		SessionTimeoutMinutes: 60, Resolution: "1920x1080", FrameRate: 30,
	}
	require.NoError(t, minimum.Validate())
	require.NoError(t, maximum.Validate())

	for name, field := range map[string]func(*BrowserWorkerSettings) *int{
		"cpu":     func(w *BrowserWorkerSettings) *int { return &w.CPUMilli },
		"memory":  func(w *BrowserWorkerSettings) *int { return &w.MemoryMiB },
		"pids":    func(w *BrowserWorkerSettings) *int { return &w.PidsLimit },
		"timeout": func(w *BrowserWorkerSettings) *int { return &w.SessionTimeoutMinutes },
		"fps":     func(w *BrowserWorkerSettings) *int { return &w.FrameRate },
	} {
		t.Run(name, func(t *testing.T) {
			low, high := minimum, maximum
			*field(&low)--
			*field(&high)++
			require.Error(t, low.Validate())
			require.Error(t, high.Validate())
		})
	}
	for _, resolution := range []string{"", "0x0", "1280x720 ", "1024x768", "1280x720 -option"} {
		worker := DefaultBrowserWorkerSettings()
		worker.Resolution = resolution
		require.Error(t, worker.Validate(), resolution)
	}
}
