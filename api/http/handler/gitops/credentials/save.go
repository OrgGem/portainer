package credentials

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/audit"
	"github.com/portainer/portainer/api/audit/trace"
	"github.com/portainer/portainer/api/dataservices/source"
	"github.com/portainer/portainer/api/dataservices/team"
	users "github.com/portainer/portainer/api/dataservices/user"
	gittypes "github.com/portainer/portainer/api/git/types"
	cred "github.com/portainer/portainer/api/gitops/credentials"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/response"
)

// Recheck every connection after validation, preserving unrelated changes
// (e.g. a new polling interval or new access grants) from the latest row.
func (h *Handler) recheck(tx portainer.Transaction, user source.UserContext, targets []portainer.Source, allLinked int) ([]portainer.Source, error) {
	svc := h.sources(tx)
	if allLinked > 0 {
		current, err := svc.ReadAll(user, linked(allLinked))
		if err != nil {
			return nil, err
		}
		if len(current) != len(targets) {
			return nil, errStale
		}
	}
	fresh := make([]portainer.Source, 0, len(targets))
	for _, before := range targets {
		now, err := svc.Read(user, before.ID)
		if err != nil || !gitSource(*now) || !now.Git.SameConnection(before.Git) {
			return nil, errStale
		}
		fresh = append(fresh, *now)
	}
	return fresh, nil
}

func (h *Handler) link(tx portainer.Transaction, user source.UserContext, id int, targets []portainer.Source) error {
	svc := h.sources(tx)
	for _, s := range targets {
		s.Git.Authentication = &gittypes.GitAuthentication{GitCredentialID: id}
		s.Status = portainer.SourceStatusHealthy
		s.StatusError = ""
		s.LastSync = time.Now().Unix()
		if err := svc.Update(user, s.ID, &s); err != nil {
			return err
		}
	}
	return nil
}

type saveResponse struct {
	ID      int    `json:"id"`
	Version uint64 `json:"version"`
}

// @id GitOpsCredentialCreate
// @summary Create a reusable Git credential
// @description Creates a new reusable Git credential (optionally converting an existing inline source token).
// @description **Access policy**: administrator
// @tags gitops
// @security ApiKeyAuth
// @security jwt
// @accept json
// @produce json
// @param body body payload true "Git credential payload"
// @success 201 {object} saveResponse
// @failure 400 "Invalid request or connection check failed"
// @failure 403 "Access denied"
// @failure 404 "Source not found"
// @failure 409 "Duplicate name or concurrent change"
// @failure 500 "Server error"
// @router /gitops/credentials [post]
func (h *Handler) create(w http.ResponseWriter, r *http.Request, user source.UserContext, id int) *httperror.HandlerError {
	return h.save(w, r, user, id)
}

// @id GitOpsCredentialUpdate
// @summary Update a reusable Git credential
// @description Updates metadata, access grants, or rotates the personal access token of an existing Git credential.
// @description **Access policy**: administrator
// @tags gitops
// @security ApiKeyAuth
// @security jwt
// @accept json
// @produce json
// @param id path int true "Credential ID"
// @param body body payload true "Git credential payload"
// @success 200 {object} saveResponse
// @failure 400 "Invalid request or connection check failed"
// @failure 403 "Access denied"
// @failure 404 "Credential not found"
// @failure 409 "Duplicate name or version conflict"
// @failure 500 "Server error"
// @router /gitops/credentials/{id} [put]
func (h *Handler) update(w http.ResponseWriter, r *http.Request, user source.UserContext, id int) *httperror.HandlerError {
	return h.save(w, r, user, id)
}

func (h *Handler) save(w http.ResponseWriter, r *http.Request, user source.UserContext, id int) *httperror.HandlerError {
	var p payload
	if err := decode(w, r, &p); err != nil {
		return err
	}
	if (p.ID != 0 && p.ID != id) || p.RepoURL != "" {
		return httperror.BadRequest("Invalid credential save request", nil)
	}
	p.ID = id
	ch, bad := h.prepare(user, p, false)
	if bad != nil {
		return bad
	}
	if ch.verify && len(ch.targets) > 0 && !h.validate(r.Context(), ch, nil).Success {
		return httperror.BadRequest("Connection check failed. Test the linked repositories for details. No changes were saved.", nil)
	}
	err := h.db.Connection().UpdateTx(func(tx portainer.Transaction) error {
		if err := r.Context().Err(); err != nil {
			return err
		}
		var current *cred.Credential
		action := "Created"
		if id != 0 {
			var err error
			current, err = h.store.Read(tx, id)
			if err != nil {
				return err
			}
			if current.Version != p.Version {
				return errStale
			}
			ch.next.History = current.History
			action = "Updated settings"
			if p.Token != "" {
				action = "Rotated token"
			}
		} else if p.SourceID != 0 {
			action = fmt.Sprintf("Converted source #%d", p.SourceID)
		}
		// Check grants in the same transaction as the new policy. Unknown IDs
		// must not confer access to future accounts. On updates, silently prune
		// grants that were already on the credential before the account/team was
		// deleted so emergency PAT rotation is never blocked.
		conn := h.db.Connection()
		if len(ch.next.UserAccesses) > 0 {
			validUsers := make([]portainer.UserID, 0, len(ch.next.UserAccesses))
			for _, uid := range ch.next.UserAccesses {
				exists, err := tx.KeyExists(users.BucketName, conn.ConvertToKey(int(uid)))
				if err != nil {
					return err
				}
				if !exists {
					if current != nil && slices.Contains(current.UserAccesses, uid) {
						continue
					}
					return errInvalidGrant
				}
				validUsers = append(validUsers, uid)
			}
			ch.next.UserAccesses = validUsers
		}
		if len(ch.next.TeamAccesses) > 0 {
			validTeams := make([]portainer.TeamID, 0, len(ch.next.TeamAccesses))
			for _, tid := range ch.next.TeamAccesses {
				exists, err := tx.KeyExists(team.BucketName, conn.ConvertToKey(int(tid)))
				if err != nil {
					return err
				}
				if !exists {
					if current != nil && slices.Contains(current.TeamAccesses, tid) {
						continue
					}
					return errInvalidGrant
				}
				validTeams = append(validTeams, tid)
			}
			ch.next.TeamAccesses = validTeams
		}
		all, err := h.store.List(tx)
		if err != nil {
			return err
		}
		for _, c := range all {
			if c.ID != id && strings.EqualFold(c.Name, ch.next.Name) {
				return errDuplicate
			}
		}
		var fresh []portainer.Source
		if ch.verify {
			fresh, err = h.recheck(tx, user, ch.targets, id)
			if err != nil {
				return err
			}
		}
		ch.next.History = append(ch.next.History, event(user, action))
		token := p.Token
		if id == 0 {
			token = ch.token
		}
		if err := h.store.Save(tx, &ch.next, token); err != nil {
			return err
		}
		if p.SourceID != 0 {
			return h.link(tx, user, ch.next.ID, fresh)
		}
		for _, s := range fresh {
			if err := h.sources(tx).UpdateSyncStatus(user, s.ID, portainer.SourceStatusHealthy, ""); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return h.failure(err)
	}
	trace.Enrich(r.Context(), func(e *audit.Event) {
		e.TargetID = strconv.Itoa(ch.next.ID)
		e.Revision = fmt.Sprint(ch.next.Version)
		if p.Token != "" {
			if id != 0 {
				e.Action = "git_credential.rotate"
			}
			trace.Change(e, "token", "", "changed")
		}
	})
	status := http.StatusOK
	if id == 0 {
		status = http.StatusCreated
	}
	return response.JSONWithStatus(w, saveResponse{ID: ch.next.ID, Version: ch.next.Version}, status)
}

type assignment struct {
	SourceIDs []portainer.SourceID `json:"sourceIds"`
	DryRun    bool                 `json:"dryRun"`
	Version   uint64               `json:"version"`
}

// @id GitOpsCredentialAssign
// @summary Assign a Git credential to existing GitOps sources
// @description Validates and optionally links a saved Git credential to one or more GitOps Git sources.
// @description **Access policy**: administrator
// @tags gitops
// @security ApiKeyAuth
// @security jwt
// @accept json
// @produce json
// @param id path int true "Credential ID"
// @param body body assignment true "Source assignment payload"
// @success 200 {object} report
// @failure 400 "Invalid selection"
// @failure 403 "Access denied"
// @failure 404 "Credential not found"
// @failure 409 "Credential or source changed"
// @failure 500 "Server error"
// @router /gitops/credentials/{id}/assign [post]
func (h *Handler) assign(w http.ResponseWriter, r *http.Request, user source.UserContext, id int) *httperror.HandlerError {
	var p assignment
	if err := decode(w, r, &p); err != nil {
		return err
	}
	if len(p.SourceIDs) == 0 {
		return httperror.BadRequest("Select at least one source", nil)
	}
	c, err := h.read(id, p.Version)
	if err != nil {
		return h.failure(err)
	}
	all, err := h.db.Source().ReadAll(user, gitSource)
	if err != nil {
		return h.failure(err)
	}
	byID := make(map[portainer.SourceID]portainer.Source, len(all))
	inUse := make(map[string]portainer.SourceID)
	for _, s := range all {
		byID[s.ID] = s
		if linkedID(s) == id {
			url, _ := gittypes.NormalizeURL(s.Git.URL)
			inUse[url] = s.ID
		}
	}
	ch := &change{next: *c}
	for _, sid := range p.SourceIDs {
		s, ok := byID[sid]
		if !ok || sid <= 0 {
			return httperror.BadRequest("Invalid or duplicate source selection", nil)
		}
		delete(byID, sid)
		ch.targets = append(ch.targets, s)
	}
	ch.token, err = h.store.Token(c)
	if err != nil {
		return h.failure(err)
	}
	result := h.validate(r.Context(), ch, inUse)
	if p.DryRun || !result.Success {
		trace.Enrich(r.Context(), func(e *audit.Event) {
			if p.DryRun {
				e.Action = "git_credential.assignment.preview"
			}
			if !result.Success {
				e.Result = "failed"
				e.ReasonCode = "source_validation_failed"
			}
		})
		return response.JSON(w, result)
	}
	err = h.db.Connection().UpdateTx(func(tx portainer.Transaction) error {
		if err := r.Context().Err(); err != nil {
			return err
		}
		current, err := h.store.Read(tx, id)
		if err != nil {
			return err
		}
		if current.Version != c.Version {
			return errStale
		}
		fresh, err := h.recheck(tx, user, ch.targets, 0)
		if err != nil {
			return err
		}
		if err := h.link(tx, user, id, fresh); err != nil {
			return err
		}
		return h.store.RecordEvent(tx, id, event(user, fmt.Sprintf("Assigned to %d source(s)", len(fresh))))
	})
	if err != nil {
		return h.failure(err)
	}
	return response.JSON(w, result)
}
