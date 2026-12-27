package security

import (
	"slices"
	"strings"

	p "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/stacks/stackconfig"
	"github.com/portainer/portainer/pkg/authorization"
)

// WorkloadScope is request-scoped. Never cache project names across requests:
// deleting and recreating a stack under the same name changes its identity.
type WorkloadScope struct {
	projects map[string]*p.Stack
	services map[p.StackID][]string
}

func NewWorkloadScope(store dataservices.DataStoreTx, access *authorization.StandaloneAccess) (*WorkloadScope, error) {
	if access == nil || access.Domain == nil || access.CustomRole == nil {
		return nil, ErrStandaloneRoleDenied
	}
	s := &WorkloadScope{projects: map[string]*p.Stack{}, services: map[p.StackID][]string{}}
	if !slices.ContainsFunc(access.CustomRole.Resources, func(r p.AccessResource) bool { return r.Kind == "stack" || r.Kind == "service" }) {
		return s, nil
	}
	stacks, err := store.Stack().ReadAll()
	if err != nil {
		return nil, err
	}
	for i := range stacks {
		stack := &stacks[i]
		if stack.Type != p.DockerComposeStack || !slices.Contains(access.Domain.Endpoints, stack.EndpointID) {
			continue
		}
		if _, exists := s.projects[stack.Name]; exists {
			s.projects[stack.Name] = nil
			continue
		}
		s.projects[stack.Name] = stack
	}
	return s, nil
}

// Container keeps the immutable Docker identity even when inheriting stack
// rights. Names alone, a stale Compose project or an unknown service never
// grant inherited access. An explicit container rule takes precedence.
func (s *WorkloadScope) Container(id string, labels map[string]string) p.AccessResource {
	target := p.AccessResource{Kind: "container", ID: id}
	stack := s.projects[labels["com.docker.compose.project"]]
	service := labels["com.docker.compose.service"]
	if stack == nil || service == "" || strings.EqualFold(labels["com.docker.compose.oneoff"], "true") {
		return target
	}
	services, loaded := s.services[stack.ID]
	if !loaded {
		services, _ = stackconfig.Services(stack)
		s.services[stack.ID] = services
	}
	if slices.Contains(services, service) {
		target.EndpointID, target.StackID, target.Service = stack.EndpointID, stack.ID, service
	}
	return target
}
