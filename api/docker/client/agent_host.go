package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/resourcemetrics"
	"github.com/portainer/portainer/pkg/fips"
)

// AgentHostMetrics uses the same TLS and signing settings as Docker requests.
// The handler is an Agent extension outside Docker's versioned API.
func (f *ClientFactory) AgentHostMetrics(ctx context.Context, ep *portainer.Endpoint) (resourcemetrics.Usage, error) {
	var result struct {
		Version int
		Host    resourcemetrics.Usage
	}
	u, err := url.Parse(ep.URL)
	if err != nil || ep.Type != portainer.AgentOnDockerEnvironment || u.Host == "" || u.User != nil {
		return result.Host, errors.New("invalid Agent address")
	}
	scheme := "http"
	if ep.TLSConfig.TLS {
		scheme = "https"
	}
	address := url.URL{Scheme: scheme, Host: u.Host, Path: "/host/metrics"}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address.String(), nil)
	if err != nil {
		return result.Host, err
	}
	headers, err := agentClientHeaders(f.signatureService, "", fips.FIPSMode())
	if err != nil {
		return result.Host, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	cli, err := httpClient(ep, nil)
	if err != nil {
		return result.Host, err
	}
	defer cli.CloseIdleConnections()
	cli.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := cli.Do(req)
	if err != nil {
		return result.Host, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&result) != nil || result.Version != 1 || result.Host.State != "host" {
		return resourcemetrics.Usage{}, errors.New("Agent host metrics unavailable")
	}
	return result.Host, nil
}
