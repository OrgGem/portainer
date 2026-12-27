package teammemberships

import (
	"net/http"
	"slices"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/internal/endpointutils"
	"github.com/portainer/portainer/api/kubernetes/cli"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/rs/zerolog/log"

	"github.com/gorilla/mux"
)

// Handler is the HTTP handler used to handle team membership operations.
type Handler struct {
	*mux.Router
	DataStore        dataservices.DataStore
	K8sClientFactory *cli.ClientFactory
}

// NewHandler creates a handler to manage team membership operations.
func NewHandler(bouncer security.BouncerService) *Handler {
	h := &Handler{
		Router: mux.NewRouter(),
	}

	h.Use(bouncer.TeamLeaderAccess)

	h.Handle("/team_memberships", httperror.LoggerHandler(h.teamMembershipCreate)).Methods(http.MethodPost)
	h.Handle("/team_memberships", httperror.LoggerHandler(h.teamMembershipList)).Methods(http.MethodGet)
	h.Handle("/team_memberships/{id}", httperror.LoggerHandler(h.teamMembershipUpdate)).Methods(http.MethodPut)
	h.Handle("/team_memberships/{id}", httperror.LoggerHandler(h.teamMembershipDelete)).Methods(http.MethodDelete)

	return h
}

func (handler *Handler) updateUserServiceAccounts(membership *portainer.TeamMembership) {
	handler.ReconcileMemberships(membership.UserID, membership.TeamID)
}

// ReconcileMemberships runs after a successful commit from team management,
// Access control or identity sync. A team can grant access directly or through
// an environment group. Only contact each affected cluster once.
func (handler *Handler) ReconcileMemberships(user portainer.UserID, changed ...portainer.TeamID) {
	if handler.K8sClientFactory == nil || len(changed) == 0 {
		return
	}
	groups := map[portainer.EndpointGroupID]portainer.EndpointGroup{}
	var endpoints []portainer.Endpoint
	var remaining []int
	err := handler.DataStore.ViewTx(func(tx dataservices.DataStoreTx) error {
		rows, err := tx.EndpointGroup().ReadAll()
		if err != nil {
			return err
		}
		for _, g := range rows {
			groups[g.ID] = g
		}
		memberships, err := tx.TeamMembership().TeamMembershipsByUserID(user)
		if err != nil {
			return err
		}
		for _, m := range memberships {
			remaining = append(remaining, int(m.TeamID))
		}
		endpoints, err = tx.Endpoint().ReadAll(func(ep portainer.Endpoint) bool {
			if !endpointutils.IsKubernetesEndpoint(&ep) {
				return false
			}
			return slices.ContainsFunc(changed, func(id portainer.TeamID) bool {
				_, direct := ep.TeamAccessPolicies[id]
				_, inherited := groups[ep.GroupID].TeamAccessPolicies[id]
				return direct || inherited
			})
		})
		return err
	})
	if err != nil {
		log.Error().Err(err).Int("user_id", int(user)).Msg("failed fetching access for Kubernetes reconciliation")
		return
	}
	for _, endpoint := range endpoints {
		client, err := handler.K8sClientFactory.GetPrivilegedKubeClient(&endpoint)
		if err != nil {
			log.Error().Err(err).Int("environment_id", int(endpoint.ID)).Msg("failed getting kube client for environment")
			continue
		}
		group := groups[endpoint.GroupID]
		if hasGrant(user, remaining, endpoint.UserAccessPolicies, endpoint.TeamAccessPolicies) || hasGrant(user, remaining, group.UserAccessPolicies, group.TeamAccessPolicies) {
			err = client.SetupUserServiceAccount(int(user), remaining, endpoint.Kubernetes.Configuration.RestrictDefaultNamespace)
		} else {
			err = client.RemoveUserServiceAccountBindings(int(user))
		}
		if err != nil {
			log.Error().Err(err).Int("environment_id", int(endpoint.ID)).Int("user_id", int(user)).Msg("failed reconciling Kubernetes service account bindings")
		}
	}
}

func hasGrant(user portainer.UserID, teams []int, users portainer.UserAccessPolicies, grants portainer.TeamAccessPolicies) bool {
	if _, ok := users[user]; ok {
		return true
	}
	for _, id := range teams {
		if _, ok := grants[portainer.TeamID(id)]; ok {
			return true
		}
	}
	return false
}
