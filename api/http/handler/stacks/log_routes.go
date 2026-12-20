package stacks

import (
	"net/http"

	"github.com/portainer/portainer/api/docker/runtimeoptions"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
)

// GET returns one of three views depending on the detail and grafanaContainer
// parameters. Swagger 2 describes their shared set of optional fields.
//
//nolint:unused // Swag reads this response schema from the GET annotation.
type logMappingViews struct {
	logInventory
	logDetails
	URL string
}

// @id LogMappingUpdate
// @summary Update a draft, destination or routing intent
// @description Requires administration rights on the requested environment.
// @tags stacks
// @security ApiKeyAuth
// @security jwt
// @produce json
// @accept json
// @param environmentId query int true "Docker environment ID"
// @param track query bool false "Return Operation for managed changes and HTTP 202 while unconfirmed. Legacy callers receive 409 for saved but unconfirmed changes."
// @param body body logexport.Change true "Versioned change. Start, stop, start-search and destination management require global administration."
// @success 200 {object} logexport.ChangeResult "Success"
// @success 202 {object} logexport.ChangeResult "Saved. Check collector status with Operation.ID before reporting success."
// @failure 400 "Invalid request"
// @failure 403 "Access denied"
// @failure 409 "Configuration changed or operation unavailable"
// @failure 500 "Server error"
// @router /stacks/log-mappings [put]
func (h *Handler) logMappingUpdate(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	return h.logMappings(w, r)
}

// The action selects either container settings or an external connection.
//
//nolint:unused // Swagger schema. The two payloads are decoded separately.
type collectorPayload struct {
	runtimeoptions.Options
	Name    string `json:",omitempty"`
	FileSHA string `json:",omitempty"`
}

// @id LogCollectorAction
// @summary Manage the Vector collector
// @description Global administrator.
// @tags stacks
// @security ApiKeyAuth
// @security jwt
// @produce json
// @param environmentId query int true "Docker environment ID"
// @param hostId query string true "Confirmed Docker daemon ID"
// @accept json
// @param body body collectorPayload false "Container settings for installation or maintenance. For check-external provide Name, for connect include the verified FileSHA."
// @param containerId query string false "Full ID for external actions and managed container maintenance."
// @param image query string false "Optional Vector image reference (local tag or remote image to pull) for install, preflight, migrate, or upgrade."
// @param action query string true "Collector action" Enums(install,sync,stop,start,remove,preflight,migrate,accept,return,revert,upgrade,downgrade,configure,check-external,connect,disconnect)
// @success 200 {object} collectorStatus "Success"
// @failure 400 "Invalid request"
// @failure 403 "Access denied"
// @failure 409 "Configuration changed or operation unavailable"
// @failure 500 "Server error"
// @router /stacks/log-mappings/collector [post]
func (h *Handler) logCollectorAction(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	return h.logCollectorAPI(w, r)
}

// @id LogExportNow
// @summary Start a bounded manual export
// @description Global administrator.
// @tags stacks
// @security ApiKeyAuth
// @security jwt
// @produce json
// @accept json
// @param environmentId query int true "Docker environment ID"
// @param ruleId query string true "Export rule ID"
// @param body body jobOptions true "Container and RFC3339 time range up to 24 hours"
// @success 200 {object} exportJob "Success"
// @failure 400 "Invalid request"
// @failure 403 "Access denied"
// @failure 409 "Configuration changed or operation unavailable"
// @failure 500 "Server error"
// @router /stacks/log-mappings/runtime [post]
func (h *Handler) logExportNow(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	return h.logRuntimeAPI(w, r)
}

// @id LogRetentionPreview
// @summary Preview expired files without deleting them
// @description Global administrator.
// @tags stacks
// @security ApiKeyAuth
// @security jwt
// @produce json
// @accept json
// @param environmentId query int true "Docker environment ID"
// @param body body retentionRequest true "Preview action and proposed policy"
// @success 200 {object} logexport.RetentionReport "Success"
// @failure 400 "Invalid request"
// @failure 403 "Access denied"
// @failure 409 "Configuration changed or operation unavailable"
// @failure 500 "Server error"
// @router /stacks/log-mappings/retention [post]
func (h *Handler) logRetentionPreview(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	return h.logRetentionAPI(w, r)
}

// @id LogRetentionUpdate
// @summary Enable or disable Local Host retention
// @description Global administrator.
// @tags stacks
// @security ApiKeyAuth
// @security jwt
// @produce json
// @accept json
// @param environmentId query int true "Docker environment ID"
// @param body body retentionRequest true "Enable requires ConfirmDelete"
// @success 204 "Policy saved"
// @failure 400 "Invalid request"
// @failure 403 "Access denied"
// @failure 409 "Configuration changed or operation unavailable"
// @failure 500 "Server error"
// @router /stacks/log-mappings/retention [put]
func (h *Handler) logRetentionUpdate(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	return h.logRetentionAPI(w, r)
}

// @id LogS3Inspect
// @summary Read S3 lifecycle using the server IAM role
// @description Global administrator.
// @tags stacks
// @security ApiKeyAuth
// @security jwt
// @produce json
// @param environmentId query int true "Docker environment ID"
// @param destinationId query string true "Bound S3 destination ID"
// @success 200 {object} logexport.LifecycleStatus "Success"
// @failure 400 "Invalid request"
// @failure 403 "Access denied"
// @failure 409 "Configuration changed or operation unavailable"
// @failure 500 "Server error"
// @router /stacks/log-mappings/s3 [post]
func (h *Handler) logS3Inspect(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	return h.logS3API(w, r)
}
