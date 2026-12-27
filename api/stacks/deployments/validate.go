package deployments

import (
	"context"
	"errors"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/logs"
	"github.com/portainer/portainer/api/stacks/stackutils"
	"github.com/portainer/portainer/pkg/authorization"

	"github.com/docker/docker/client"
)

func LoadNetworkAccessTx(tx dataservices.DataStoreTx, endpointID portainer.EndpointID, user *portainer.User) (*stackutils.NetworkAccess, error) {
	if stackutils.UserIsAdminOrEndpointAdmin(user) {
		return &stackutils.NetworkAccess{Unrestricted: true}, nil
	}

	domain, _, err := authorization.ReadAccessDomain(tx, endpointID)
	if err != nil {
		return nil, err
	}
	if domain != nil && domain.Mode == "enforced" {
		memberships, err := tx.TeamMembership().TeamMembershipsByUserID(user.ID)
		if err != nil {
			return nil, err
		}
		role, decision := authorization.ResolveAccess(domain, user.ID, authorization.TeamIDs(memberships))
		if role == nil {
			return nil, errors.New("environment access was revoked")
		}
		access := &authorization.StandaloneAccess{Domain: domain, CustomRole: role, Decision: decision}
		return &stackutils.NetworkAccess{EndpointID: endpointID, UserID: user.ID, DomainAccess: access}, nil
	}
	return stackutils.LoadNetworkAccess(tx.TeamMembership(), tx.ResourceControl(), endpointID, user.ID)
}

func ValidateStackForUser(ctx context.Context, stack *portainer.Stack, endpoint *portainer.Endpoint, user *portainer.User, networkAccess *stackutils.NetworkAccess, deployer BaseStackDeployer, fileService portainer.FileService, scopedAdmin ...bool) error {
	if stack.Type != portainer.DockerComposeStack && stack.Type != portainer.DockerSwarmStack {
		return nil
	}

	if stackutils.UserIsAdminOrEndpointAdmin(user) || (len(scopedAdmin) > 0 && scopedAdmin[0]) {
		return nil
	}

	if fileService == nil {
		return errors.New("file service cannot be nil")
	}

	var dockerClient *client.Client

	if factory := deployer.GetDockerClientFactory(); factory != nil {
		var err error

		dockerClient, err = factory.CreateClient(endpoint, "", nil)
		if err != nil {
			return err
		}
		defer logs.CloseAndLogErr(dockerClient)
	}

	settings := &endpoint.SecuritySettings
	if networkAccess != nil && networkAccess.DomainAccess != nil {
		// A permissive legacy environment setting cannot confer host
		// administration through an application-level compose deployment.
		if dockerClient == nil || stackutils.IsRelativePathStack(stack) {
			return errors.New("scoped deployment requires a verified Docker host and local project files")
		}
		info, err := dockerClient.Info(ctx)
		if err != nil || info.ID == "" || info.ID != networkAccess.DomainAccess.Domain.DaemonID || info.Swarm.NodeID != "" {
			return errors.New("Docker host identity changed")
		}
		settings = &portainer.EndpointSecuritySettings{}
	}
	return stackutils.ValidateStackFiles(ctx, stack, settings, fileService, dockerClient, networkAccess)
}
