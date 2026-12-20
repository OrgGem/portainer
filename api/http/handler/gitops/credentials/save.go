package credentials

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices/source"
	"github.com/portainer/portainer/api/dataservices/team"
	users "github.com/portainer/portainer/api/dataservices/user"
	gittypes "github.com/portainer/portainer/api/git/types"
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
		// Check grants in the same transaction as the new policy. Unknown IDs
		// must not confer access to future accounts.
		conn := h.db.Connection()
		for _, uid := range ch.next.UserAccesses {
			if exists, err := tx.KeyExists(users.BucketName, conn.ConvertToKey(int(uid))); err != nil {
				return err
			} else if !exists {
				return errInvalidGrant
			}
		}
		for _, tid := range ch.next.TeamAccesses {
			if exists, err := tx.KeyExists(team.BucketName, conn.ConvertToKey(int(tid))); err != nil {
				return err
			} else if !exists {
				return errInvalidGrant
			}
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
		action := "Created"
		if id != 0 {
			current, err := h.store.Read(tx, id)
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
	status := http.StatusOK
	if id == 0 {
		status = http.StatusCreated
	}
	return response.JSONWithStatus(w, map[string]any{"id": ch.next.ID, "version": ch.next.Version}, status)
}

type assignment struct {
	SourceIDs []portainer.SourceID `json:"sourceIds"`
	DryRun    bool                 `json:"dryRun"`
	Version   uint64               `json:"version"`
}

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
