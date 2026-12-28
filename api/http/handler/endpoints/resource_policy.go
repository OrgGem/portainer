package endpoints

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/portainer/portainer/api/docker/adaptive"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/response"
)

// @id EndpointResourcePolicy
// @summary Read Docker host resource policy and recent decisions
// @description **Access policy**: Global administrators only.
// @tags endpoints
// @security ApiKeyAuth
// @security jwt
// @produce json
// @param id path int true "Environment ID"
// @success 200 {object} adaptive.Status
// @failure 400 "Invalid request"
// @failure 403 "Administrator required"
// @failure 409 "Revision conflict or unavailable host limits"
// @failure 502 "Docker unavailable"
// @router /endpoints/{id}/resource-policy [get]
func (h *Handler) endpointResourcePolicy(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	return h.resourcePolicy(w, r)
}

// @id EndpointResourcePolicyUpdate
// @summary Set Docker host resource policy
// @description **Access policy**: Global administrators only.
// @tags endpoints
// @security ApiKeyAuth
// @security jwt
// @produce json
// @param id path int true "Environment ID"
// @accept json
// @param body body adaptive.Change true "Resource policy request"
// @success 200 {object} adaptive.Status
// @failure 400 "Invalid request"
// @failure 403 "Administrator required"
// @failure 409 "Revision conflict or unavailable host limits"
// @failure 502 "Docker unavailable"
// @router /endpoints/{id}/resource-policy [put]
func (h *Handler) endpointResourcePolicyUpdate(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	return h.resourcePolicy(w, r)
}

// @id EndpointResourcePolicyRollback
// @summary Restore safe runtime settings and switch to Observe Only
// @description **Access policy**: Global administrators only.
// @tags endpoints
// @security ApiKeyAuth
// @security jwt
// @produce json
// @param id path int true "Environment ID"
// @accept json
// @param body body adaptive.Rollback true "Resource policy request"
// @success 200 {object} adaptive.Status
// @failure 400 "Invalid request"
// @failure 403 "Administrator required"
// @failure 409 "Revision conflict or unavailable host limits"
// @failure 502 "Docker unavailable"
// @router /endpoints/{id}/resource-policy/rollback [post]
func (h *Handler) endpointResourcePolicyRollback(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	return h.resourcePolicy(w, r)
}

func (h *Handler) resourcePolicy(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	w.Header().Set("Cache-Control", "no-store")
	ep, denied := h.topologyEndpoint(r)
	if denied != nil {
		return denied
	}
	var change *adaptive.Change
	rollback := r.Method == http.MethodPost
	if r.Method != http.MethodGet {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
		dec.DisallowUnknownFields()
		var input struct {
			MemoryInventoryToken string           `json:"memoryInventoryToken"`
			ReleaseID            *string          `json:"releaseId"`
			Revision             *int64           `json:"revision"`
			Policy               *json.RawMessage `json:"policy"`
		}
		if dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF || input.Revision == nil || *input.Revision < 0 || (input.Policy == nil) != (rollback || input.ReleaseID != nil) || input.ReleaseID != nil && (rollback || *input.ReleaseID == "" || len(*input.ReleaseID) > 128) {
			return httperror.BadRequest("Provide a valid revision and policy request", nil)
		}
		change = &adaptive.Change{Revision: *input.Revision, MemoryInventoryToken: input.MemoryInventoryToken}
		if input.ReleaseID != nil {
			change.ReleaseID = *input.ReleaseID
		} else if !rollback {
			policyDecoder := json.NewDecoder(bytes.NewReader(*input.Policy))
			policyDecoder.DisallowUnknownFields()
			if err := policyDecoder.Decode(&change.Policy); err != nil {
				return httperror.BadRequest("Invalid resource policy", nil)
			}
			// Legacy clients PUT the whole policy without the new member.
			// Only an explicit object (including {}) may replace overrides.
			var members struct {
				Overrides *json.RawMessage `json:"overrides"`
			}
			if err := json.Unmarshal(*input.Policy, &members); err != nil {
				return httperror.BadRequest("Invalid resource policy", nil)
			}
			change.PreserveOverrides = members.Overrides == nil
			if err := change.Policy.Validate(); err != nil {
				return httperror.BadRequest(err.Error(), nil)
			}
		}
		armed := change.Policy.MemoryProtection != nil && change.Policy.MemoryProtection.Mode == "enforce"
		if armed != (input.MemoryInventoryToken != "") || armed && len(input.MemoryInventoryToken) != 64 {
			return httperror.BadRequest("Only automatic stops require a reviewed container inventory", nil)
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	status, err := h.Adaptive.Request(ctx, ep, change, rollback)
	if errors.Is(err, adaptive.ErrConflict) {
		return &httperror.HandlerError{StatusCode: http.StatusConflict, Message: err.Error(), Err: err}
	}
	if err != nil {
		return &httperror.HandlerError{StatusCode: http.StatusBadGateway, Message: "Unable to read or apply Docker host policy", Err: err}
	}
	return response.JSON(w, status)
}
