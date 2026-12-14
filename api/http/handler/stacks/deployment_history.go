package stacks

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/gitops/runs"
	"github.com/portainer/portainer/api/http/security"
)

func localDocker(endpoint *portainer.Endpoint) bool {
	return endpoint.Type == portainer.DockerEnvironment && strings.HasPrefix(endpoint.URL, "unix://")
}

func standaloneDeploymentSupported(ep *portainer.Endpoint) bool {
	return localDocker(ep) || ep.Type == portainer.AgentOnDockerEnvironment
}

func (h *Handler) standaloneHost(ctx context.Context, endpoint *portainer.Endpoint) (string, error) {
	if h.DockerClientFactory == nil {
		return "", errors.New("Docker client unavailable")
	}
	timeout := 10 * time.Second
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client, err := h.DockerClientFactory.CreateClient(endpoint, "", &timeout)
	if err != nil {
		return "", err
	}
	defer client.Close()
	info, err := client.Info(ctx)
	if err != nil || info.ID == "" || info.Swarm.LocalNodeState != "inactive" {
		return "", errors.New("cannot verify Docker Standalone host")
	}
	return info.ID, nil
}

type deploymentPage struct {
	GrafanaLinks             map[string]string `json:",omitempty"`
	Events                   []runs.Event
	Total                    int
	LastAttempt, LastSuccess *runs.Event
	Agent                    bool `json:",omitempty"`
}

func (h *Handler) historyPage(r *http.Request, ep *portainer.Endpoint, s *portainer.Stack, user *security.RestrictedRequestContext, j runs.Journal) deploymentPage {
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	offset = max(0, min(offset, len(j.Events)))
	page := deploymentPage{
		Events: j.Events[offset:min(offset+10, len(j.Events))],
		Total:  len(j.Events), LastAttempt: j.LastAttempt, LastSuccess: j.LastSuccess,
		Agent: ep.Type == portainer.AgentOnDockerEnvironment,
	}
	if h.exports == nil || !security.ScopedEnvironmentAdmin(user, ep.ID) || !standaloneDeploymentSupported(ep) {
		return page
	}
	target, ok := h.exports.search[ep.ID]
	if !ok || target.EnvironmentID != ep.ID || page.Agent && !target.AgentCompatible() {
		return page
	}
	page.GrafanaLinks = make(map[string]string)
	for _, event := range page.Events {
		if event.Started > 0 && (event.Status == "running" || event.Status == "success" || event.Status == "failed") {
			if link := target.Dashboard(s.ID, "", "", event.Started, event.Finished); link != "" {
				page.GrafanaLinks[event.ID] = link
			}
		}
	}
	return page
}
