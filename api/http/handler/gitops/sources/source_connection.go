package sources

import (
	"context"
	"errors"
	"io"
	"net/http"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/dataservices/source"
	"github.com/portainer/portainer/api/git"
	gittypes "github.com/portainer/portainer/api/git/types"
	"github.com/portainer/portainer/api/gitops/workflows"
	"github.com/portainer/portainer/api/http/security"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/request"
	"github.com/portainer/portainer/pkg/libhttp/response"
)

// @id GitOpsSourcesTestById
// @summary Test the connection of a stored source
// @description Tests connectivity for a GitOps source, applying optional overrides to the stored configuration.
// @description The test ignores the name and interval fields. To send any other field, the user must be the owner of the source or an administrator. Other users can only test the stored settings.
// @description **Access policy**: authenticated
// @tags gitops
// @security ApiKeyAuth
// @security jwt
// @accept json
// @produce json
// @param id path int true "Source identifier"
// @param body body GitSourceUpdatePayload false "Optional changes to the stored settings, used only for this test. A field that is not sent keeps its stored value. Fields other than name and interval need write access to the source"
// @success 200 {object} ConnectionTestResult "Connection test result"
// @failure 400 "Invalid request payload"
// @failure 403 "Access denied, or the request changes settings and the user has no write access to the source"
// @failure 404 "Source not found"
// @failure 500 "Server error"
// @router /gitops/sources/{id}/test [post]
func (h *Handler) sourceTestConnection(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	sourceID, err := request.RetrieveNumericRouteVariableValue(r, "id")
	if err != nil {
		return httperror.BadRequest("Invalid source identifier route variable", err)
	}

	securityContext, err := security.RetrieveRestrictedRequestContext(r)
	if err != nil {
		return httperror.InternalServerError("Unable to retrieve info from request context", err)
	}

	var payload GitSourceUpdatePayload
	if err := request.DecodeAndValidateJSONPayload(r, &payload); err != nil && !errors.Is(err, io.EOF) {
		return httperror.BadRequest("Invalid request payload", err)
	}

	userContext := source.NewUserContext(securityContext.User, securityContext.UserMemberships)

	change, handlerErr := h.prepareSourceChanges(r, userContext, portainer.SourceID(sourceID), payload)
	if handlerErr != nil {
		return handlerErr
	}

	result := testSourceConnection(r.Context(), h.gitService, change.candidate)

	return response.JSON(w, result)
}

type ConnectionTestResult struct {
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
}

// @id GitOpsSourcesTest
// @summary Test a Git source connection
// @description Tests connectivity for Git connection details that have not been persisted yet.
// @description **Access policy**: authenticated
// @tags gitops
// @security ApiKeyAuth
// @security jwt
// @accept json
// @produce json
// @param body body GitSourceCreatePayload true "Git connection details"
// @success 200 {object} ConnectionTestResult "Connection test result"
// @failure 400 "Invalid request payload"
// @failure 403 "Access denied"
// @failure 500 "Server error"
// @router /gitops/sources/test [post]
func (h *Handler) gitSourceTest(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	var payload GitSourceCreatePayload
	if err := request.DecodeAndValidateJSONPayload(r, &payload); err != nil {
		return httperror.BadRequest("Invalid request payload", err)
	}

	securityContext, err := security.RetrieveRestrictedRequestContext(r)
	if err != nil {
		return httperror.InternalServerError("Unable to retrieve info from request context", err)
	}
	user := source.NewUserContext(securityContext.User, securityContext.UserMemberships)
	src, handlerErr := h.prepareGitSource(user, payload)
	if handlerErr != nil {
		return handlerErr
	}

	result := testSourceConnection(r.Context(), h.gitService, src.Git)

	return response.JSON(w, result)
}

func hasConnectionOverrides(payload GitSourceUpdatePayload) bool {
	return payload != GitSourceUpdatePayload{Name: payload.Name, Interval: payload.Interval}
}

type connectionChange struct {
	original         *gittypes.GitSource
	candidate        *gittypes.GitSource
	verifyBeforeSave bool
}

// prepareSourceChanges applies the same access rules to dry runs and real updates.
func (h *Handler) prepareSourceChanges(r *http.Request, user source.UserContext, id portainer.SourceID, payload GitSourceUpdatePayload) (*connectionChange, *httperror.HandlerError) {
	var src *portainer.Source
	err := h.dataStore.ViewTx(func(tx dataservices.DataStoreTx) error {
		var handlerErr *httperror.HandlerError
		src, handlerErr = ReadSource(tx, user, id)
		if handlerErr != nil {
			return handlerErr
		}
		return nil
	})
	if err != nil {
		return nil, response.TxErrorResponse(err)
	}
	if hasConnectionOverrides(payload) && !source.UserCanWriteSource(src, user) {
		return nil, httperror.Forbidden("Overriding the source configuration requires write access to the source", source.ErrNotEnoughPermission)
	}

	change := &connectionChange{}
	if src.Git != nil {
		change.original = new(*src.Git)
	}
	if err := ApplyGitSourceChangesWithRequest(r, src, payload); err != nil {
		return nil, httperror.BadRequest("Unable to apply source changes", err)
	}

	cfg := src.Git
	change.candidate = cfg
	destinationChanged := change.original == nil || cfg.URL != change.original.URL || cfg.TLSSkipVerify != change.original.TLSSkipVerify
	if auth := cfg.Authentication; auth != nil && auth.GitCredentialID != 0 && (payload.CredentialID != nil || destinationChanged) {
		if err := source.BindCredential(h.dataStore.Connection(), user, cfg, auth.GitCredentialID); err != nil {
			return nil, credentialError(err)
		}
		normalized, err := gittypes.NormalizeURL(gittypes.SanitizeURL(cfg.URL))
		if err != nil {
			return nil, httperror.BadRequest("Unable to apply source changes", err)
		}
		cfg.URL = normalized
		change.verifyBeforeSave = true
	} else {
		change.verifyBeforeSave = payload.Authentication != nil && isNonEmptyCredential(payload.Authentication.Password)
	}
	return change, nil
}

func credentialError(err error) *httperror.HandlerError {
	switch {
	case errors.Is(err, source.ErrCredentialAccess):
		return httperror.Forbidden("You cannot use this Git credential", source.ErrCredentialAccess)
	case errors.Is(err, source.ErrCredentialInvalid):
		return httperror.BadRequest("Cannot use this Git credential for the repository", err)
	default:
		return httperror.InternalServerError("Unable to load Git credential", err)
	}
}

// testSourceConnection verifies that a git repository is reachable with the given config.
func testSourceConnection(ctx context.Context, gitService portainer.GitService, config *gittypes.GitSource) ConnectionTestResult {
	username, password, err := gittypes.ResolveCredentials(config.Authentication, config.URL, config.TLSSkipVerify)
	if err != nil {
		return ConnectionTestResult{Error: gittypes.ErrAuthenticationFailure.Error()}
	}

	if _, err := gitService.ListRefs(ctx, config.URL, username, password, true, config.TLSSkipVerify); err != nil {
		return ConnectionTestResult{Success: false, Error: git.ClientError(err).Error()}
	}

	return ConnectionTestResult{Success: true}
}

func (h *Handler) testAndSaveSourceConnection(ctx context.Context, userContext source.UserContext, src *portainer.Source) (*portainer.Source, error) {
	if h.gitService == nil || src.Git == nil {
		return src, nil
	}

	result := testSourceConnection(ctx, h.gitService, src.Git)

	var checkErr error
	if !result.Success {
		checkErr = errors.New(result.Error)
	}

	var updated *portainer.Source
	if err := h.dataStore.UpdateTx(func(tx dataservices.DataStoreTx) error {
		// A connection or credential rotation may have superseded this test.
		current, err := tx.Source().Read(userContext, src.ID)
		if err != nil {
			return err
		}
		if !current.Git.SameConnection(src.Git) {
			updated = current
			return nil
		}
		if err := workflows.SaveSourceStatus(tx, userContext, src.ID, checkErr); err != nil {
			return err
		}

		var readErr error
		updated, readErr = tx.Source().Read(userContext, src.ID)

		return readErr
	}); err != nil {
		return nil, err
	}

	return updated, nil
}
