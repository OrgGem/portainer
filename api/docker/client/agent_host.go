package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/resourcemetrics"
	"github.com/portainer/portainer/pkg/fips"
)

// AgentHostMetrics uses the same TLS and signing settings as Docker requests.
// The handler is an Agent extension outside Docker's versioned API.
func (f *ClientFactory) AgentHostMetrics(ctx context.Context, ep *portainer.Endpoint) (resourcemetrics.Usage, error) {
	var result struct {
		ServedAt time.Time
		Version  int
		Host     resourcemetrics.Usage
	}
	started := time.Now().UTC()
	headers, err := f.readAgentHost(ctx, ep, "", &result)
	if err != nil {
		return resourcemetrics.Usage{}, err
	}
	if result.Version != 1 || result.Host.State != "host" {
		return resourcemetrics.Usage{}, errors.New("Agent host metrics unavailable")
	}
	// Compare times from one clock. A cached response retains its original
	// age even on a host with a skewed clock. Include the full round trip
	// conservatively. Older Agents supply the standard HTTP Date header.
	served := result.ServedAt
	if served.IsZero() {
		if d, err := http.ParseTime(headers.Get("Date")); err == nil {
			served = d.Add(time.Second) // HTTP Date truncates fractional seconds
		}
	}
	if !served.IsZero() && !result.Host.SampledAt.IsZero() {
		age := served.Sub(result.Host.SampledAt)
		if age < 0 {
			return resourcemetrics.Usage{}, errors.New("Agent host metrics unavailable: invalid measurement time")
		}
		result.Host.SourceSampledAt = result.Host.SampledAt
		result.Host.SampledAt = started.Add(-age)
	}
	return result.Host, nil
}

// AgentHostMemory requires the response to identify this admission read. An
// older Agent returning the ordinary 30 second sample cannot grant credit.
func (f *ClientFactory) AgentHostMemory(ctx context.Context, ep *portainer.Endpoint) (resourcemetrics.MemorySnapshot, error) {
	var result struct {
		Sample int64
		Memory resourcemetrics.MemorySnapshot
	}
	sample := time.Now().UnixNano()
	_, err := f.readAgentHost(ctx, ep, "view=admission&sample="+strconv.FormatInt(sample, 10), &result)
	if err != nil {
		return resourcemetrics.MemorySnapshot{}, err
	}
	m := result.Memory
	if sample != result.Sample || m.Total <= 0 || m.Available < 0 || m.Available > m.Total {
		return resourcemetrics.MemorySnapshot{}, errors.New("fresh Agent memory sample unavailable")
	}
	return m, nil
}

func (f *ClientFactory) readAgentHost(ctx context.Context, ep *portainer.Endpoint, query string, target any) (http.Header, error) {
	req, cli, err := f.agentHostRequest(ctx, ep, http.MethodGet, "/host/metrics", query, nil)
	if err != nil {
		return nil, err
	}
	defer cli.CloseIdleConnections()
	resp, err := cli.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(target) != nil {
		return nil, errors.New("Agent host metrics unavailable")
	}
	return resp.Header, nil
}

// Use the same destination validation, TLS, and Agent identity for host
// metrics and policy sync. Never redirect a signed request to another host.
func (f *ClientFactory) agentHostRequest(ctx context.Context, ep *portainer.Endpoint, method, path, query string, body io.Reader) (*http.Request, *http.Client, error) {
	if ep == nil {
		return nil, nil, errors.New("invalid Agent address")
	}
	u, err := url.Parse(ep.URL)
	if err != nil || ep.Type != portainer.AgentOnDockerEnvironment || u.Host == "" || u.User != nil {
		return nil, nil, errors.New("invalid Agent address")
	}
	scheme := "http"
	if ep.TLSConfig.TLS {
		scheme = "https"
	}
	address := url.URL{Scheme: scheme, Host: u.Host, Path: path, RawQuery: query}
	req, err := http.NewRequestWithContext(ctx, method, address.String(), body)
	if err != nil {
		return nil, nil, err
	}
	headers, err := agentClientHeaders(f.signatureService, "", fips.FIPSMode())
	if err != nil {
		return nil, nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	cli, err := httpClient(ep, nil)
	if err != nil {
		return nil, nil, err
	}
	cli.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return req, cli, nil
}
