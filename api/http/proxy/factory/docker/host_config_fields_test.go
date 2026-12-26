package docker

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHostConfigPlacement(t *testing.T) {
	require.NoError(t, validateHostConfigPlacement([]byte(`{"Image":"sample","Env":["ENV=dev"],"Labels":{"Memory":"blue"},"HostConfig":{"Memory":67108864,"Dns":["192.0.2.1"]}}`)))
	require.ErrorContains(t, validateHostConfigPlacement([]byte(`{"Image":"sample","Memory":67108864}`)), "HostConfig")
	require.ErrorContains(t, validateHostConfigPlacement([]byte(`{"Image":"sample","Dns":[]}`)), "HostConfig")
}
