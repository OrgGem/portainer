package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/docker/docker/client"
	portainer "github.com/portainer/portainer/api"
)

var execVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+$`)
var execIdentifier = regexp.MustCompile(`^[a-f0-9]{64}$`)

// OpenExecStream starts a non-TTY exec previously created by the server. Use
// HTTP Upgrade via the configured transport: the Docker SDK's raw hijack dial
// cannot recover TLS settings wrapped by the Agent's NodeNameTransport.
func (f *ClientFactory) OpenExecStream(ctx context.Context, endpoint *portainer.Endpoint, cli *client.Client, execID string) (io.ReadWriteCloser, error) {
	version := cli.ClientVersion()
	if !execIdentifier.MatchString(execID) || !execVersion.MatchString(version) {
		return nil, errors.New("invalid Docker exec identity")
	}
	path := "/v" + version + "/exec/" + execID + "/start"
	payload := strings.NewReader(`{"Detach":false,"Tty":false}`)
	var req *http.Request
	var transport *http.Client
	var err error
	switch {
	case endpoint.Type == portainer.AgentOnDockerEnvironment:
		req, transport, err = f.agentHostRequest(ctx, endpoint, http.MethodPost, path, "", payload)
	case endpoint.Type == portainer.DockerEnvironment && strings.HasPrefix(endpoint.URL, "unix://"):
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, "http://api.moby.localhost"+path, payload)
		transport = cli.HTTPClient()
	default:
		return nil, errUnsupportedEnvironmentType
	}
	if err != nil {
		return nil, err
	}
	defer transport.CloseIdleConnections()
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "tcp")
	req.Header.Set("Content-Type", "application/json")
	// http.Client.Timeout wraps the response body in a read-only reader.
	// The caller bounds the session and explicitly closes the upgraded stream.
	transport.Timeout = 0
	transport.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	handshake, cancel := context.WithCancel(ctx)
	timer := time.AfterFunc(15*time.Second, cancel)
	defer timer.Stop()
	resp, err := transport.Do(req.WithContext(handshake))
	if err != nil {
		cancel()
		return nil, err
	}
	stream, ok := resp.Body.(io.ReadWriteCloser)
	if resp.StatusCode != http.StatusSwitchingProtocols || !ok {
		cancel()
		resp.Body.Close()
		return nil, errors.New("Docker exec stream upgrade failed")
	}
	return &execStream{stream, cancel}, nil
}

type execStream struct {
	io.ReadWriteCloser
	cancel context.CancelFunc
}

func (s *execStream) Close() error {
	s.cancel()
	return s.ReadWriteCloser.Close()
}
