package portainer

import (
	"cmp"
	"os"
)

// RemoteBrowserImageEnvVar supplies the remote browser image while the setting is empty.
const RemoteBrowserImageEnvVar = "PORTAINER_BROWSER_IMAGE"

// EffectiveRemoteBrowserImage is the image remote browser sessions run. Remote
// browser is disabled when it is empty.
func (s *Settings) EffectiveRemoteBrowserImage() string {
	return cmp.Or(s.RemoteBrowserImage, os.Getenv(RemoteBrowserImageEnvVar))
}
