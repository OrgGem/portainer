package credentials

import (
	"fmt"
	"net/http"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices/source"
	"github.com/portainer/portainer/api/dataservices/team"
	users "github.com/portainer/portainer/api/dataservices/user"
	gittypes "github.com/portainer/portainer/api/git/types"
	cred "github.com/portainer/portainer/api/gitops/credentials"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/response"
)

type resource struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
	URL  string `json:"url,omitempty"`
}

type candidate struct {
	resource
	Username      string `json:"username"`
	CredentialID  int    `json:"credentialId"`
	HasInline     bool   `json:"hasInline"`
	TLSSkipVerify bool   `json:"tlsSkipVerify"`
}

type view struct {
	cred.Credential
	Status    string     `json:"status"`
	CanManage bool       `json:"canManage"`
	Sources   []resource `json:"sources"`
	Workflows []resource `json:"workflows"`
}

func gitSource(s portainer.Source) bool {
	return s.Type == portainer.SourceTypeGit && s.Git != nil
}

func linkedID(s portainer.Source) int {
	if gitSource(s) && s.Git.Authentication != nil {
		return s.Git.Authentication.GitCredentialID
	}
	return 0
}

func linked(id int) func(portainer.Source) bool {
	return func(s portainer.Source) bool { return id > 0 && linkedID(s) == id }
}

func sourceInfo(s portainer.Source) resource {
	return resource{ID: int(s.ID), Name: s.Name, URL: gittypes.SanitizeURL(s.Git.URL)}
}

// @id GitOpsCredentialCandidates
// @summary List Git sources eligible for credential assignment
// @description Returns GitOps Git sources visible to administrators along with their current credential linkage.
// @description **Access policy**: administrator
// @tags gitops
// @security ApiKeyAuth
// @security jwt
// @produce json
// @success 200 {array} candidate
// @failure 403 "Access denied"
// @failure 500 "Server error"
// @router /gitops/credentials/candidates [get]
func (h *Handler) candidates(w http.ResponseWriter, _ *http.Request, user source.UserContext, _ int) *httperror.HandlerError {
	sources, err := h.db.Source().ReadAll(user, gitSource)
	if err != nil {
		return h.failure(err)
	}
	result := make([]candidate, 0, len(sources))
	for _, s := range sources {
		item := candidate{resource: sourceInfo(s), CredentialID: linkedID(s), TLSSkipVerify: s.Git.TLSSkipVerify}
		if auth := s.Git.Authentication; auth != nil {
			item.Username = auth.Username
			item.HasInline = item.CredentialID == 0 && auth.Password != ""
		}
		result = append(result, item)
	}
	return response.JSON(w, result)
}

// @id GitOpsCredentialsList
// @summary List reusable Git credentials
// @description Returns reusable Git credentials accessible to the authenticated user without exposing secret tokens.
// @description **Access policy**: authenticated
// @tags gitops
// @security ApiKeyAuth
// @security jwt
// @produce json
// @success 200 {array} view
// @failure 403 "Access denied"
// @failure 500 "Server error"
// @router /gitops/credentials [get]
func (h *Handler) list(w http.ResponseWriter, _ *http.Request, user source.UserContext, _ int) *httperror.HandlerError {
	var all []cred.Credential
	conn := h.db.Connection()
	err := conn.ViewTx(func(tx portainer.Transaction) error {
		var err error
		all, err = h.store.List(tx)
		if err != nil || !user.IsAdmin() {
			return err
		}
		for i := range all {
			if len(all[i].UserAccesses) > 0 {
				kept := make([]portainer.UserID, 0, len(all[i].UserAccesses))
				for _, uid := range all[i].UserAccesses {
					exists, err := tx.KeyExists(users.BucketName, conn.ConvertToKey(int(uid)))
					if err != nil {
						return err
					}
					if exists {
						kept = append(kept, uid)
					}
				}
				all[i].UserAccesses = kept
			}
			if len(all[i].TeamAccesses) > 0 {
				kept := make([]portainer.TeamID, 0, len(all[i].TeamAccesses))
				for _, tid := range all[i].TeamAccesses {
					exists, err := tx.KeyExists(team.BucketName, conn.ConvertToKey(int(tid)))
					if err != nil {
						return err
					}
					if exists {
						kept = append(kept, tid)
					}
				}
				all[i].TeamAccesses = kept
			}
		}
		return nil
	})
	if err != nil {
		return h.failure(err)
	}
	result := make([]view, 0, len(all))
	index := make(map[int]*view)
	for _, c := range all {
		if !c.CanUse(user) {
			continue
		}
		if !user.IsAdmin() {
			c.History = nil
			c.UserAccesses = nil
			c.TeamAccesses = nil
		}
		result = append(result, view{Credential: c, CanManage: user.IsAdmin(), Status: "unknown", Sources: []resource{}, Workflows: []resource{}})
		index[c.ID] = &result[len(result)-1]
	}
	if user.IsAdmin() && len(result) > 0 {
		if err := h.usage(user, index); err != nil {
			return h.failure(err)
		}
	}
	now := time.Now().UTC()
	for i, c := range result {
		switch {
		case c.ExpiresAt == "":
			continue
		case c.ExpiresAt < now.Format(time.DateOnly):
			result[i].Status = "expired"
		case c.ExpiresAt <= now.AddDate(0, 0, 14).Format(time.DateOnly):
			if result[i].Status != "error" {
				result[i].Status = "expiring"
			}
		}
	}
	return response.JSON(w, result)
}

// Only global administrators can see cross-Source and cross-workflow usage.
func (h *Handler) usage(user source.UserContext, index map[int]*view) error {
	sources, err := h.db.Source().ReadAll(user, gitSource)
	if err != nil {
		return err
	}
	bySource := make(map[portainer.SourceID]*view)
	for _, s := range sources {
		v := index[linkedID(s)]
		if v == nil {
			continue
		}
		bySource[s.ID] = v
		if s.Status == portainer.SourceStatusError {
			v.Status = "error"
		} else if len(v.Sources) == 0 && s.Status == portainer.SourceStatusHealthy {
			v.Status = "healthy"
		} else if s.Status != portainer.SourceStatusHealthy && v.Status != "error" {
			v.Status = "unknown"
		}
		v.Sources = append(v.Sources, sourceInfo(s))
	}
	if len(bySource) == 0 {
		return nil
	}
	workflows, err := h.db.Workflow().ReadAll()
	if err != nil {
		return err
	}
	for _, wf := range workflows {
		name := wf.Name
		if name == "" {
			name = fmt.Sprintf("Workflow #%d", wf.ID)
		}
		seen := make(map[int]bool)
		for _, a := range wf.Artifacts {
			for _, f := range a.Files {
				if v := bySource[f.SourceID]; v != nil && !seen[v.ID] {
					v.Workflows = append(v.Workflows, resource{ID: int(wf.ID), Name: name})
					seen[v.ID] = true
				}
			}
		}
	}
	return nil
}
