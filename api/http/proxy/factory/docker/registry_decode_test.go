package docker

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Registry credentials are chosen from this image, so it must be decoded the
// way the daemon decodes it, including Unicode case folding of keys.
func TestServiceSpecImageMatchesDaemonDecoding(t *testing.T) {
	const body = `{"TaskTemplate":{"ContainerSpec":{"Image":"registry.example.com/first"}},"TaſkTemplate":{"ContainerSpec":{"Image":"registry.example.com/second"}}}`
	image, err := ServiceSpecImage(httptest.NewRequest(http.MethodPost, "/services/create", strings.NewReader(body)))
	require.NoError(t, err)
	require.Equal(t, "registry.example.com/second", image)
}
