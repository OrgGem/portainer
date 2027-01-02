package imagesyncjobs

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/portainer/portainer/pkg/imagesync"
)

// Host is a Docker daemon a job reads from or writes to.
type Host struct {
	Name   string
	Engine *imagesync.Engine
	// Agent is the address peers reach the host's Agent at. It is empty for a
	// daemon on the Server's own socket.
	Agent string
}

// Connector opens the daemon of an environment.
type Connector func(ep *portainer.Endpoint) (*Host, error)

type agentAPI interface {
	AgentAPI(ep *portainer.Endpoint) (*http.Client, string, http.Header, error)
}

// Supports reports whether images can be copied from or to the environment: a
// Linux Docker host on the Server's socket or behind an Agent.
func Supports(ep *portainer.Endpoint) bool {
	return runtimepolicy.Eligible(ep) &&
		(ep.Type == portainer.AgentOnDockerEnvironment || strings.HasPrefix(ep.URL, "unix://"))
}

// NewConnector connects to environments the way the Docker proxy does.
func NewConnector(agents agentAPI) Connector {
	return func(ep *portainer.Endpoint) (*Host, error) {
		if !Supports(ep) {
			return nil, fmt.Errorf("%s is not a Docker host on a local socket or an Agent", ep.Name)
		}
		if ep.Type == portainer.DockerEnvironment {
			return &Host{Name: ep.Name, Engine: imagesync.Local(strings.TrimPrefix(ep.URL, "unix://"))}, nil
		}
		client, base, headers, err := agents.AgentAPI(ep)
		if err != nil {
			return nil, err
		}
		u, err := url.Parse(base)
		if err != nil || u.Scheme != "https" {
			return nil, errors.New("image sync needs an Agent reached over TLS")
		}
		return &Host{Name: ep.Name, Engine: &imagesync.Engine{Client: client, Base: base, Header: headers}, Agent: base}, nil
	}
}

// fingerprint reads the certificate the source host must expect of the target.
func (h *Host) fingerprint(ctx context.Context) (string, error) {
	u, err := url.Parse(h.Agent)
	if err != nil {
		return "", err
	}
	return imagesync.Fingerprint(ctx, u.Host)
}
