package stacks

import (
	"fmt"
	"slices"
	"strings"

	p "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/stacks/logexport"
	"github.com/portainer/portainer/pkg/authorization"
)

// Scope archive access using the *retained* rule's exact source identity.
// Reusing a project or a container name cannot recover a retired grant.
func logSourceTarget(ep p.EndpointID, stacks []p.Stack, source, service string) p.AccessResource {
	if id, ok := strings.CutPrefix(source, "container/"); ok && len(id) == 64 && service == "" {
		return p.AccessResource{Kind: "container", ID: id}
	}
	for i := range stacks {
		s := &stacks[i]
		if s.EndpointID == ep && s.Type == p.DockerComposeStack && source == fmt.Sprintf("stack/%d/%d", s.ID, s.CreationDate) {
			target := security.StackTarget(s)
			if service != "" {
				target.Kind, target.Service = "service", service
			}
			return target
		}
	}
	return p.AccessResource{}
}

func allowsLogSource(a *authorization.StandaloneAccess, target p.AccessResource, feature string) bool {
	if target.Kind == "" || !a.Allows(feature, target) {
		return false
	}
	if target.Kind == "container" {
		return a.Allows("containers.view", target)
	}
	// Partitions contain all replicas, and many codecs omit container_id.
	// Never load a complete partition if a replica-specific exception could
	// exclude a record that cannot be attributed after parsing.
	if strings.HasPrefix(feature, "archive.") && slices.ContainsFunc(a.CustomRole.Resources, func(resource p.AccessResource) bool {
		return resource.Kind == "container" && resource.Permissions != nil && !a.Allows(feature, resource)
	}) {
		return false
	}
	return true
}

// Keep only the source, destination and template metadata used by visible
// rules. Connection fingerprints, retention and editor drafts are admin data.
func (e *logDetails) limitLogInventory(a *authorization.StandaloneAccess, stacks []p.Stack) {
	visible := map[string]bool{}
	destinations := map[string]bool{}
	templates := map[string]bool{}
	filter := func(source string, def *logexport.Definition) bool {
		if def == nil || !allowsLogSource(a, logSourceTarget(e.ID, stacks, source, def.Service), "vector.view") {
			return false
		}
		def.ContainerIDs = slices.DeleteFunc(def.ContainerIDs, func(id string) bool {
			return !a.Allows("containers.view", p.AccessResource{Kind: "container", ID: id})
		})
		destinations[def.DestinationID] = true
		templates[def.TemplateID] = true
		return true
	}
	e.Config.Rules = slices.DeleteFunc(e.Config.Rules, func(rule logexport.Rule) bool {
		return !allowsLogSource(a, logSourceTarget(e.ID, stacks, rule.SourceID, rule.Definition.Service), "vector.view")
	})
	for i := range e.Config.Rules {
		r := &e.Config.Rules[i]
		visible[r.SourceID] = true
		filter(r.SourceID, &r.Definition)
		if !filter(r.SourceID, r.Previous) {
			r.Previous = nil
		}
	}
	e.Sources = slices.DeleteFunc(e.Sources, func(src logSource) bool { return !visible[src.ID] })
	for i := range e.Sources {
		src := &e.Sources[i]
		src.Services = slices.DeleteFunc(src.Services, func(s string) bool {
			return !allowsLogSource(a, logSourceTarget(e.ID, stacks, src.ID, s), "vector.view")
		})
		src.Containers = slices.DeleteFunc(src.Containers, func(c logReplica) bool {
			target := logSourceTarget(e.ID, stacks, src.ID, c.Service)
			if !allowsLogSource(a, target, "vector.view") {
				return true
			}
			return !a.Allows("containers.view", p.AccessResource{Kind: "container", ID: c.ID, EndpointID: e.ID, StackID: src.StackID, Service: c.Service})
		})
	}
	e.Config.Destinations = slices.DeleteFunc(e.Config.Destinations, func(d logexport.Destination) bool { return !destinations[d.ID] })
	e.Config.Templates = slices.DeleteFunc(e.Config.Templates, func(t logexport.Template) bool { return !templates[t.ID] || (t.SourceID != "" && !visible[t.SourceID]) })
	e.Config.Retention = nil
}
