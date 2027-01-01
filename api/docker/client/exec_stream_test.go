package client

import (
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	dockerclient "github.com/docker/docker/client"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/pkg/testhelpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func execTestClient(t *testing.T, version string) *dockerclient.Client {
	t.Helper()
	// The SDK supplies only the version. All requests go to the test Agent.
	cli, err := dockerclient.NewClientWithOpts(dockerclient.WithVersion(version))
	require.NoError(t, err)
	t.Cleanup(func() { _ = cli.Close() })
	return cli
}

func TestOpenExecStreamSignedTLSAgent(t *testing.T) {
	id := strings.Repeat("a1", 32)
	input := []byte{0, '\r', '\n', 0xff, 0x80}
	output := []byte{1, 0, 0, 0, 0, 0, 0, 3, 0xff, 0, '\n'}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.NotNil(t, r.TLS)
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/v1.51/exec/"+id+"/start", r.RequestURI)
		assert.Equal(t, testhelpers.StubPublicKey, r.Header.Get(portainer.PortainerAgentPublicKeyHeader))
		assert.Equal(t, testhelpers.StubSignature, r.Header.Get(portainer.PortainerAgentSignatureHeader))
		assert.Equal(t, "Upgrade", r.Header.Get("Connection"))
		assert.Equal(t, "tcp", r.Header.Get("Upgrade"))
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.JSONEq(t, `{"Detach":false,"Tty":false}`, string(body))

		conn, rw, err := http.NewResponseController(w).Hijack()
		if !assert.NoError(t, err) {
			return
		}
		defer conn.Close()
		assert.NoError(t, conn.SetDeadline(time.Now().Add(5*time.Second)))
		// Send Docker's first multiplexed frame together with the upgrade.
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
		_, _ = rw.Write(output)
		if !assert.NoError(t, rw.Flush()) {
			return
		}
		got := make([]byte, len(input))
		if _, err := io.ReadFull(rw, got); assert.NoError(t, err) && assert.Equal(t, input, got) {
			_, _ = conn.Write(got)
		}
	}))
	defer srv.Close()
	ep := agentMetricsEndpoint(srv)
	ep.TLSConfig.TLS = true
	cli := execTestClient(t, "1.51")
	f := NewClientFactory(testhelpers.NewStubSignatureService(), nil)

	// The same call must reject the private test certificate until trusted.
	stream, err := f.OpenExecStream(t.Context(), ep, cli, id)
	require.Error(t, err)
	require.Nil(t, stream)
	ep.TLSConfig.TLSCACertPath = filepath.Join(t.TempDir(), "ca.pem")
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	require.NoError(t, os.WriteFile(ep.TLSConfig.TLSCACertPath, ca, 0600))

	stream, err = f.OpenExecStream(t.Context(), ep, cli, id)
	require.NoError(t, err)
	defer stream.Close()
	got := make([]byte, len(output))
	_, err = io.ReadFull(stream, got)
	require.NoError(t, err)
	require.Equal(t, output, got)
	n, err := stream.Write(input)
	require.NoError(t, err)
	require.Equal(t, len(input), n)
	got = make([]byte, len(input))
	_, err = io.ReadFull(stream, got)
	require.NoError(t, err)
	require.Equal(t, input, got)
}

func TestOpenExecStreamRejectsInvalidIdentity(t *testing.T) {
	f := NewClientFactory(testhelpers.NewFailingSignatureService(), nil)
	ep := &portainer.Endpoint{Type: portainer.AgentOnDockerEnvironment}
	valid := strings.Repeat("a", 64)
	for _, tc := range []struct{ version, id string }{
		{"1.51", ""},
		{"1.51", valid[:63]},
		{"1.51", valid + "a"},
		{"1.51", valid[:63] + "g"},
		{"1.51", valid + "/start"},
		{"1.51/path", valid},
		{"1x51", valid},
	} {
		stream, err := f.OpenExecStream(t.Context(), ep, execTestClient(t, tc.version), tc.id)
		require.ErrorContains(t, err, "invalid Docker exec identity")
		require.Nil(t, stream)
	}
}

func TestOpenExecStreamRejectsRedirect(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) != 1 {
			w.WriteHeader(http.StatusOK)
			return
		}
		http.Redirect(w, r, "/redirected", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	f := NewClientFactory(testhelpers.NewStubSignatureService(), nil)
	stream, err := f.OpenExecStream(t.Context(), agentMetricsEndpoint(srv), execTestClient(t, "1.51"), strings.Repeat("c", 64))
	require.ErrorContains(t, err, "Docker exec stream upgrade failed")
	require.Nil(t, stream)
	require.EqualValues(t, 1, calls.Load(), "never replay signed Agent headers on redirect")
}
