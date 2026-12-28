package endpoints

import (
	"net/http"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/docker/adaptive"
	dockerclient "github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/api/docker/resourcemetrics"
	"github.com/portainer/portainer/api/http/proxy"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/internal/authorization"
	"github.com/portainer/portainer/api/kubernetes/cli"
	"github.com/portainer/portainer/api/pendingactions"
	"github.com/portainer/portainer/api/stacks/logexport"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"

	"github.com/gorilla/mux"
)

const hiddenEdgeID = "[REDACTED]"

func hideFields(endpoint *portainer.Endpoint, hideEdgeCredentials bool) {
	endpoint.AzureCredentials = portainer.AzureCredentials{}
	if len(endpoint.Snapshots) > 0 {
		endpoint.Snapshots[0].SnapshotRaw = portainer.DockerSnapshotRaw{}
	}

	if !hideEdgeCredentials {
		return
	}

	endpoint.EdgeKey = ""
	if endpoint.EdgeID != "" {
		endpoint.EdgeID = hiddenEdgeID
	}
}

// Handler is the HTTP handler used to handle environment(endpoint) operations.
type Handler struct {
	*mux.Router
	requestBouncer         security.BouncerService
	DataStore              dataservices.DataStore
	FileService            portainer.FileService
	ProxyManager           *proxy.Manager
	ReverseTunnelService   portainer.ReverseTunnelService
	SnapshotService        portainer.SnapshotService
	K8sClientFactory       *cli.ClientFactory
	ComposeStackManager    portainer.ComposeStackManager
	AuthorizationService   *authorization.Service
	DockerClientFactory    *dockerclient.ClientFactory
	BindAddress            string
	BindAddressHTTPS       string
	PendingActionsService  *pendingactions.PendingActionsService
	PullLimitCheckDisabled bool
	LogTargets             logexport.TopologyTargets
	resourceMetrics        *resourcemetrics.Cache
	Adaptive               *adaptive.Controller
	containerSamples       containerSampler
	observations           observationReads
}

// NewHandler creates a handler to manage environment(endpoint) operations.
func NewHandler(bouncer security.BouncerService) *Handler {
	h := &Handler{
		Router:          mux.NewRouter(),
		requestBouncer:  bouncer,
		resourceMetrics: resourcemetrics.NewCache(),
		observations:    observationReads{slots: make(chan struct{}, 6)},
	}

	h.Handle("/endpoints/{id}/resource-policy", bouncer.AdminAccess(httperror.LoggerHandler(h.endpointResourcePolicy))).Methods(http.MethodGet)
	h.Handle("/endpoints/{id}/resource-policy", bouncer.AdminAccess(httperror.LoggerHandler(h.endpointResourcePolicyUpdate))).Methods(http.MethodPut)
	h.Handle("/endpoints/{id}/resource-policy/rollback", bouncer.AdminAccess(httperror.LoggerHandler(h.endpointResourcePolicyRollback))).Methods(http.MethodPost)
	h.Handle("/endpoints/{id}/traffic/operations/{operationID}", bouncer.AdminAccess(httperror.LoggerHandler(h.trafficAPI))).Methods(http.MethodGet)
	for path, methods := range map[string][]string{
		"gateway|images|stats|revisions|summary": {"GET"}, "routes": {"GET", "PUT"}, "gateway/actions|preview|apply|rollback": {"POST"},
	} {
		h.Handle("/endpoints/{id}/traffic/{resource:"+path+"}", bouncer.AdminAccess(httperror.LoggerHandler(h.trafficAPI))).Methods(methods...)
	}
	h.Handle("/endpoints",
		bouncer.AdminAccess(httperror.LoggerHandler(h.endpointCreate))).Methods(http.MethodPost)
	h.Handle("/endpoints/{id}/settings",
		bouncer.AdminAccess(httperror.LoggerHandler(h.endpointSettingsUpdate))).Methods(http.MethodPut)
	h.Handle("/endpoints/{id}/vault",
		bouncer.AdminAccess(httperror.LoggerHandler(h.endpointVaultGet))).Methods(http.MethodGet)
	h.Handle("/endpoints/{id}/vault",
		bouncer.AdminAccess(httperror.LoggerHandler(h.endpointVaultUpdate))).Methods(http.MethodPut)
	h.Handle("/endpoints/{id}/association",
		bouncer.AdminAccess(httperror.LoggerHandler(h.endpointAssociationDelete))).Methods(http.MethodDelete)
	h.Handle("/endpoints/snapshot",
		bouncer.AdminAccess(httperror.LoggerHandler(h.endpointSnapshots))).Methods(http.MethodPost)
	h.Handle("/endpoints",
		bouncer.RestrictedAccess(httperror.LoggerHandler(h.endpointList))).Methods(http.MethodGet)
	h.Handle("/endpoints/agent_versions",
		bouncer.RestrictedAccess(httperror.LoggerHandler(h.agentVersions))).Methods(http.MethodGet)
	h.Handle("/endpoints/summary",
		bouncer.RestrictedAccess(httperror.LoggerHandler(h.endpointSummaryCounts))).Methods(http.MethodGet)
	h.Handle("/endpoints/relations", bouncer.AdminAccess(httperror.LoggerHandler(h.updateRelations))).Methods(http.MethodPut)

	h.Handle("/endpoints/{id}",
		bouncer.RestrictedAccess(httperror.LoggerHandler(h.endpointInspect))).Methods(http.MethodGet)
	h.Handle("/endpoints/{id}/topology/observed",
		bouncer.AdminAccess(httperror.LoggerHandler(h.endpointTopologyObserved))).Methods(http.MethodGet)
	h.Handle("/endpoints/{id}/topology",
		bouncer.AdminAccess(httperror.LoggerHandler(h.endpointTopology))).Methods(http.MethodGet)
	h.Handle("/endpoints/{id}/monitoring/metrics",
		bouncer.RestrictedAccess(httperror.LoggerHandler(h.workloadMetrics))).Methods(http.MethodGet)
	h.Handle("/endpoints/{id}/metrics",
		bouncer.RestrictedAccess(httperror.LoggerHandler(h.endpointMetrics))).Methods(http.MethodGet)
	h.Handle("/endpoints/{id}/containers/metrics",
		bouncer.RestrictedAccess(httperror.LoggerHandler(h.containersMetrics))).Methods(http.MethodGet)
	h.Handle("/endpoints/{id}/containers/{containerId}/metrics",
		bouncer.RestrictedAccess(httperror.LoggerHandler(h.containerMetrics))).Methods(http.MethodGet)
	h.Handle("/endpoints/{id}",
		bouncer.AdminAccess(httperror.LoggerHandler(h.endpointUpdate))).Methods(http.MethodPut)
	h.Handle("/endpoints/{id}",
		bouncer.AdminAccess(httperror.LoggerHandler(h.endpointDelete))).Methods(http.MethodDelete)
	h.Handle("/endpoints/delete",
		bouncer.AdminAccess(httperror.LoggerHandler(h.endpointDeleteBatch))).Methods(http.MethodPost)
	h.Handle("/endpoints/{id}/dockerhub/{registryId}",
		bouncer.AuthenticatedAccess(httperror.LoggerHandler(h.endpointDockerhubStatus))).Methods(http.MethodGet)
	h.Handle("/endpoints/{id}/snapshot",
		bouncer.AdminAccess(httperror.LoggerHandler(h.endpointSnapshot))).Methods(http.MethodPost)
	h.Handle("/endpoints/{id}/registries",
		bouncer.AuthenticatedAccess(httperror.LoggerHandler(h.endpointRegistriesList))).Methods(http.MethodGet)
	h.Handle("/endpoints/{id}/registries/{registryId}",
		bouncer.AuthenticatedAccess(httperror.LoggerHandler(h.endpointRegistryAccess))).Methods(http.MethodPut)

	h.Handle("/endpoints/global-key", bouncer.PublicAccess(httperror.LoggerHandler(h.endpointCreateGlobalKey))).Methods(http.MethodPost)
	h.Handle("/endpoints/{id}/forceupdateservice",
		bouncer.AuthenticatedAccess(httperror.LoggerHandler(h.endpointForceUpdateService))).Methods(http.MethodPut)

	// DEPRECATED
	h.Handle("/endpoints/{id}/status", bouncer.PublicAccess(httperror.LoggerHandler(h.endpointStatusInspect))).Methods(http.MethodGet)
	h.Handle("/endpoints", bouncer.AdminAccess(httperror.LoggerHandler(h.endpointDeleteBatchDeprecated))).Methods(http.MethodDelete)

	return h
}
