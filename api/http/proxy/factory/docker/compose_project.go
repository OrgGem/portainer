package docker

import (
	"encoding/json" //nolint:depguard // must decode like the Docker daemon
	"errors"
	"net/http"
	"slices"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/consts"
	"github.com/portainer/portainer/api/internal/authorization"
	"github.com/portainer/portainer/api/logs"
	"github.com/portainer/portainer/api/stacks/stackutils"

	"github.com/docker/docker/client"
)

// ErrComposeProjectForbidden is returned when a user claims another stack
var ErrComposeProjectForbidden = errors.New("forbidden to create a container in a stack you cannot access")

// Access inheritance and log export trust the Compose project label, so only a
// user with access to a stack may claim its name. Docker copies image labels
// into the container, so they count too.
func (transport *Transport) authorizeComposeProject(request *http.Request, userID portainer.UserID, body []byte, getClient func() (*client.Client, error)) error {
	var spec struct {
		Image  string
		Labels map[string]string
	}
	if err := json.Unmarshal(body, &spec); err != nil {
		return err
	}

	stacks, err := transport.dataStore.Stack().ReadAll()
	if err != nil {
		return err
	}
	resourceControls, err := transport.dataStore.ResourceControl().ReadAll()
	if err != nil {
		return err
	}

	// Nothing to protect: avoid inspecting the image.
	managed := func(stack portainer.Stack) bool { return stack.EndpointID == transport.endpoint.ID }
	restricted := func(rc portainer.ResourceControl) bool { return rc.Type == portainer.StackResourceControl }
	if !slices.ContainsFunc(stacks, managed) && !slices.ContainsFunc(resourceControls, restricted) {
		return nil
	}

	project, labelled := spec.Labels[consts.ComposeStackNameLabel]
	if !labelled && spec.Image != "" {
		cli, err := getClient()
		if err != nil {
			return err
		}
		defer logs.CloseAndLogErr(cli)

		image, err := cli.ImageInspect(request.Context(), spec.Image)
		if client.IsErrNotFound(err) {
			return nil // Docker rejects the create itself
		}
		if err != nil {
			return err
		}
		if image.Config != nil {
			project = image.Config.Labels[consts.ComposeStackNameLabel]
		}
	}
	if project == "" {
		return nil
	}

	resourceControl := authorization.GetResourceControlByResourceIDAndType(stackutils.ResourceControlID(transport.endpoint.ID, project), portainer.StackResourceControl, resourceControls)
	if resourceControl == nil {
		// A managed stack without a resource control is administrator only.
		if slices.ContainsFunc(stacks, func(stack portainer.Stack) bool { return managed(stack) && stack.Name == project }) {
			return ErrComposeProjectForbidden
		}
		return nil
	}

	memberships, err := transport.dataStore.TeamMembership().TeamMembershipsByUserID(userID)
	if err != nil {
		return err
	}
	access, err := transport.standaloneAccess(request)
	if err != nil {
		return err
	}
	allowed, err := transport.userCanAccessResource(userID, authorization.TeamIDs(memberships), resourceControls, getClient, resourceControl.ResourceID, "", portainer.StackResourceControl, access)
	if err != nil {
		return err
	}
	if !allowed {
		return ErrComposeProjectForbidden
	}

	return nil
}
