package client

import (
	"errors"
	"net/http"
	"net/url"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/pkg/fips"
)

// AgentAPI returns what calling an Agent takes: a client without a total
// timeout, for transfers that run for many minutes, the Agent's address and the
// headers that identify this Server.
func (f *ClientFactory) AgentAPI(ep *portainer.Endpoint) (*http.Client, string, http.Header, error) {
	if ep == nil || ep.Type != portainer.AgentOnDockerEnvironment {
		return nil, "", nil, errors.New("not an Agent environment")
	}
	u, err := url.Parse(ep.URL)
	if err != nil || u.Host == "" || u.User != nil {
		return nil, "", nil, errors.New("invalid Agent address")
	}
	scheme := "http"
	if ep.TLSConfig.TLS {
		scheme = "https"
	}
	values, err := agentClientHeaders(f.signatureService, "", fips.FIPSMode())
	if err != nil {
		return nil, "", nil, err
	}
	headers := http.Header{}
	for key, value := range values {
		headers.Set(key, value)
	}
	unlimited := time.Duration(0)
	client, err := httpClient(ep, &unlimited)
	if err != nil {
		return nil, "", nil, err
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return client, scheme + "://" + u.Host, headers, nil
}
