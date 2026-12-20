package credentials

import (
	"fmt"
	"net/http"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices/source"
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
	Username     string `json:"username"`
	CredentialID int    `json:"credentialId"`
	HasInline    bool   `json:"hasInline"`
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

func (h *Handler) candidates(w http.ResponseWriter, _ *http.Request, user source.UserContext, _ int) *httperror.HandlerError {
	sources, err := h.db.Source().ReadAll(user, gitSource)
	if err != nil {
		return h.failure(err)
	}
	result := make([]candidate, 0, len(sources))
	for _, s := range sources {
		item := candidate{resource: sourceInfo(s), CredentialID: linkedID(s)}
		if auth := s.Git.Authentication; auth != nil {
			item.Username = auth.Username
			item.HasInline = item.CredentialID == 0 && auth.Password != ""
		}
		result = append(result, item)
	}
	return response.JSON(w, result)
}

func (h *Handler) list(w http.ResponseWriter, _ *http.Request, user source.UserContext, _ int) *httperror.HandlerError {
	var all []cred.Credential
	err := h.db.Connection().ViewTx(func(tx portainer.Transaction) error {
		var err error
		all, err = h.store.List(tx)
		return err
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
			result[i].Status = "expiring"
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
