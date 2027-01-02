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
