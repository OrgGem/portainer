package sources

import (
	"errors"
	"net/http"
	"strings"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/dataservices/source"
	gittypes "github.com/portainer/portainer/api/git/types"
	"github.com/portainer/portainer/api/http/security"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/request"
	"github.com/portainer/portainer/pkg/libhttp/response"
	"github.com/portainer/portainer/pkg/validate"

	"github.com/rs/zerolog/log"
)

const redactedSecretPlaceholder = "[REDACTED]"

var (
	ErrNotGitSource      = errors.New("source is not a Git source")
	errConnectionChanged = errors.New("source connection changed during verification")
)

// GitSourceUpdatePayload holds the parameters for updating a git-backed source
type GitSourceUpdatePayload struct {
	Name                *string                         `json:"name"`
	URL                 *string                         `json:"url"`
	TLSSkipVerify       *bool                           `json:"tlsSkipVerify"`
	Authentication      *GitAuthenticationUpdatePayload `json:"authentication"`
	CredentialID        *int                            `json:"credentialId,omitempty"`
	ClearAuthentication bool                            `json:"clearAuthentication,omitempty"`
	Interval            *string                         `json:"interval"`
}

type GitAuthenticationUpdatePayload struct {
	Username *string `json:"username"`
	Password *string `json:"password"`
}

// Validate implements the portainer.Validatable interface
func (payload *GitSourceUpdatePayload) Validate(_ *http.Request) error {
	if payload.URL != nil && !validate.IsURL(*payload.URL) {
		return errors.New("invalid repository URL. Must correspond to a valid URL format")
	}

	if err := validateAuthentication(payload.CredentialID, payload.Authentication != nil, payload.ClearAuthentication); err != nil {
		return err
	}

	if payload.Interval != nil {
		return validateInterval(*payload.Interval)
	}

	return nil
}

// @id GitOpsSourcesUpdateGit
// @summary Update a Git source
// @description Updates an existing GitOps source backed by a Git repository.
// @description **Access policy**: authenticated
// @tags gitops
// @security ApiKeyAuth
// @security jwt
// @accept json
// @produce json
// @param id path int true "Source identifier"
// @param body body GitSourceUpdatePayload true "Git source details"
// @success 200 {object} portainer.Source
// @failure 400 "Invalid request payload"
// @failure 403 "Access denied"
// @failure 404 "Source not found"
// @failure 409 "A source with this URL and credentials already exists"
// @failure 500 "Server error"
// @router /gitops/sources/{id} [put]
func (h *Handler) gitSourceUpdate(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	id, err := request.RetrieveNumericRouteVariableValue(r, "id")
	if err != nil {
		return httperror.BadRequest("Invalid source identifier route variable", err)
	}

	var payload GitSourceUpdatePayload

	if err := request.DecodeAndValidateJSONPayload(r, &payload); err != nil {
		return httperror.BadRequest("Invalid request payload", err)
	}

	securityContext, err := security.RetrieveRestrictedRequestContext(r)
	if err != nil {
		return httperror.InternalServerError("Unable to retrieve info from request context", err)
	}

	sourceID := portainer.SourceID(id)
	userContext := source.NewUserContext(securityContext.User, securityContext.UserMemberships)

	var change *connectionChange
	preVerifiedConnection := false
	if hasConnectionOverrides(payload) {
		var handlerErr *httperror.HandlerError
		change, handlerErr = h.prepareSourceChanges(r, userContext, sourceID, payload)
		if handlerErr != nil {
			return handlerErr
		}

		// Test replacements outside the database transaction. A failed test
		// must leave the previous authentication intact.
		if change.verifyBeforeSave && h.gitService != nil {
			result := testSourceConnection(r.Context(), h.gitService, change.candidate)
			if !result.Success {
				return httperror.BadRequest("Unable to connect to Git repository with provided credentials: "+result.Error, errors.New(result.Error))
			}
			preVerifiedConnection = true
		}
	}

	var src *portainer.Source

	if err := h.dataStore.UpdateTx(func(tx dataservices.DataStoreTx) error {
		var err error

		if src, err = tx.Source().Read(userContext, sourceID); err != nil {
			return err
		}

		if change != nil && !src.Git.SameConnection(change.original) {
			return errConnectionChanged
		}

		if err := ApplyGitSourceChangesWithRequest(r, src, payload); err != nil {
			return err
		}

		if preVerifiedConnection {
			src.Status = portainer.SourceStatusHealthy
			src.StatusError = ""
			src.LastSync = time.Now().Unix()
		} else {
			src.Status = portainer.SourceStatusUnknown
			src.StatusError = ""
		}

		if err := tx.Source().Update(userContext, src.ID, src); err != nil {
			return err
		}
		// Update binds the current credential inside this transaction. Do not
		// report success for a token rotated while ListRefs was in flight.
		if preVerifiedConnection && src.Git.Authentication.GitCredentialVersion != change.candidate.Authentication.GitCredentialVersion {
			return errConnectionChanged
		}
		return nil
	}); h.dataStore.IsErrObjectNotFound(err) {
		return httperror.NotFound("Unable to find a source with the specified identifier", err)
	} else if errors.Is(err, ErrNotGitSource) {
		return httperror.BadRequest("Source is not a Git source", err)
	} else if errors.Is(err, source.ErrNotEnoughPermission) {
		return httperror.Forbidden("Not enough permissions to update source", err)
	} else if errors.Is(err, errConnectionChanged) {
		return httperror.Conflict("Git connection changed. Reload the source and retry", err)
	} else if errors.Is(err, source.ErrCredentialAccess) || errors.Is(err, source.ErrCredentialInvalid) {
		return credentialError(err)
	} else if errors.Is(err, source.ErrDuplicateSource) {
		return httperror.Conflict("A source with this URL and credentials already exists", err)
	} else if err != nil {
		return httperror.InternalServerError("Unable to update source", err)
	}

	if !preVerifiedConnection {
		if src, err = h.testAndSaveSourceConnection(r.Context(), userContext, src); err != nil {
			return httperror.InternalServerError("Unable to persist source status", err)
		}
	}

	if err := h.sourceScheduler.Reconcile(src.ID); err != nil {
		log.Warn().Err(err).Int("source_id", int(src.ID)).Msg("source scheduler reconcile failed after source update")
	}

	src.Git = gittypes.SanitizeGitSource(src.Git)

	return response.JSON(w, src)
}

// ApplyGitSourceChanges applies the payload changes to the source in place
func ApplyGitSourceChanges(src *portainer.Source, payload GitSourceUpdatePayload) error {
	return ApplyGitSourceChangesWithRequest(nil, src, payload)
}

// ApplyGitSourceChangesWithRequest applies payload changes while protecting token-authenticated
// API/MCP requests from accidentally clearing stored credentials with an empty authentication object.
func ApplyGitSourceChangesWithRequest(r *http.Request, src *portainer.Source, payload GitSourceUpdatePayload) error {
	if err := ApplyBaseGitSourceChanges(src, payload); err != nil {
		return err
	}

	if payload.ClearAuthentication {
		src.Git.Authentication = nil
		return nil
	}

	if payload.CredentialID != nil {
		if current := src.Git.Authentication; current == nil || current.GitCredentialID != *payload.CredentialID {
			src.Git.Authentication = &gittypes.GitAuthentication{GitCredentialID: *payload.CredentialID}
		}
		return nil
	}

	if payload.Authentication == nil {
		return nil
	}

	if auth := src.Git.Authentication; auth != nil && auth.GitCredentialID != 0 {
		// A saved account cannot be edited through a source. Require a fresh PAT
		// to switch to manual authentication, even for non-token clients.
		if !isNonEmptyCredential(payload.Authentication.Password) {
			if user := payload.Authentication.Username; isNonEmptyCredential(user) && *user != auth.Username {
				return errors.New("switching from a saved credential requires a new personal access token")
			}
			return nil
		}
		src.Git.Authentication = nil
	}

	if *payload.Authentication == (GitAuthenticationUpdatePayload{}) {
		if isTokenAuthenticatedRequest(r) {
			return nil
		}
		src.Git.Authentication = nil
		return nil
	}

	src.Git.Authentication = ApplyAuthChanges(src.Git.Authentication, *payload.Authentication)

	return nil
}

// ApplyBaseGitSourceChanges applies the non-authentication field changes (name,
// URL, reference, TLS) to the source in place, ensuring src.Git is set
func ApplyBaseGitSourceChanges(src *portainer.Source, payload GitSourceUpdatePayload) error {
	if src.Type != portainer.SourceTypeGit {
		return ErrNotGitSource
	}

	if payload.Name != nil && strings.TrimSpace(*payload.Name) != "" {
		src.Name = *payload.Name
	}

	if src.Git == nil {
		src.Git = &gittypes.GitSource{}
	}

	if payload.URL != nil {
		src.Git.URL = *payload.URL
	}

	if payload.TLSSkipVerify != nil {
		src.Git.TLSSkipVerify = *payload.TLSSkipVerify
	}

	if payload.Interval != nil {
		src.Interval = *payload.Interval
	}

	return nil
}

// ApplyAuthChanges returns a copy of the existing authentication (or a fresh
// one when a non-empty PAT is supplied) without ever overwriting stored
// Username or Password with empty or redacted values.
func ApplyAuthChanges(existing *gittypes.GitAuthentication, payload GitAuthenticationUpdatePayload) *gittypes.GitAuthentication {
	hasUser := isNonEmptyCredential(payload.Username)
	hasPass := isNonEmptyCredential(payload.Password)

	if existing != nil {
		copied := *existing
		if hasUser {
			copied.Username = *payload.Username
		}
		if hasPass {
			copied.Password = *payload.Password
		}
		return &copied
	}

	if !hasPass {
		return nil
	}

	auth := &gittypes.GitAuthentication{
		Password: *payload.Password,
	}
	if hasUser {
		auth.Username = *payload.Username
	}

	return auth
}

func isNonEmptyCredential(val *string) bool {
	return val != nil && strings.TrimSpace(*val) != "" && strings.TrimSpace(*val) != redactedSecretPlaceholder
}

func isTokenAuthenticatedRequest(r *http.Request) bool {
	if r == nil {
		return false
	}

	return r.Header.Get(portainer.APIKeyHeader) != "" || r.Header.Get("Authorization") != ""
}
