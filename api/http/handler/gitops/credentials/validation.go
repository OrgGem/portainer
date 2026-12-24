package credentials

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices/source"
	gittypes "github.com/portainer/portainer/api/git/types"
	cred "github.com/portainer/portainer/api/gitops/credentials"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/response"
	"golang.org/x/sync/errgroup"
)

type payload struct {
	ID           int                `json:"id"`
	Version      uint64             `json:"version"`
	Name         string             `json:"name"`
	Provider     string             `json:"provider"`
	ServerURL    string             `json:"serverUrl"`
	Username     string             `json:"username"`
	Scopes       []string           `json:"scopes"`
	ExpiresAt    string             `json:"expiresAt"`
	UserAccesses []portainer.UserID `json:"userAccesses"`
	TeamAccesses []portainer.TeamID `json:"teamAccesses"`
	Token        string             `json:"token"`
	SourceID     portainer.SourceID `json:"sourceId"`
	RepoURL      string             `json:"repoUrl"`
}

type change struct {
	next    cred.Credential
	token   string
	targets []portainer.Source
	// Changing a label or access grants must work even when Git is down.
	verify bool
}

func (h *Handler) read(id int, version uint64) (*cred.Credential, error) {
	var c *cred.Credential
	err := h.db.Connection().ViewTx(func(tx portainer.Transaction) error {
		var err error
		c, err = h.store.Read(tx, id)
		if err == nil && version != c.Version {
			return errStale
		}
		return err
	})
	return c, err
}

func (h *Handler) prepare(user source.UserContext, p payload, testing bool) (*change, *httperror.HandlerError) {
	c := cred.Credential{
		ID: p.ID, Version: p.Version, Name: p.Name,
		Provider: p.Provider, ServerURL: p.ServerURL, Username: p.Username,
		Scopes: p.Scopes, ExpiresAt: p.ExpiresAt,
		UserAccesses: p.UserAccesses, TeamAccesses: p.TeamAccesses,
	}
	if err := c.Validate(); err != nil {
		return nil, httperror.BadRequest("Invalid Git credential", err)
	}
	if p.SourceID < 0 || (p.SourceID != 0 && (p.ID != 0 || p.Token != "")) || (p.ID == 0 && p.Version != 0) {
		return nil, httperror.BadRequest("Invalid credential or source selection", nil)
	}
	out := &change{next: c, token: p.Token, verify: true}
	switch {
	case p.SourceID != 0:
		s, err := h.db.Source().Read(user, p.SourceID)
		if err != nil {
			return nil, h.failure(err)
		}
		if !gitSource(*s) || linkedID(*s) != 0 || s.Git.Authentication == nil || s.Git.Authentication.Password == "" {
			return nil, httperror.BadRequest("Select a source with a manually configured token", nil)
		}
		if err := c.CheckURL(s.Git.URL, s.Git.TLSSkipVerify); err != nil {
			return nil, httperror.BadRequest("Source is incompatible with the credential", err)
		}
		if p.RepoURL != "" {
			normalized, err := gittypes.NormalizeURL(p.RepoURL)
			sourceURL, sourceErr := gittypes.NormalizeURL(s.Git.URL)
			if err != nil || sourceErr != nil || normalized != sourceURL || c.CheckURL(p.RepoURL, false) != nil {
				return nil, httperror.BadRequest("Test the original repository when converting a source", nil)
			}
		}
		out.targets = []portainer.Source{*s}
		out.token = s.Git.Authentication.Password
	case p.ID != 0:
		old, err := h.read(p.ID, p.Version)
		if err != nil {
			return nil, h.failure(err)
		}
		if c.ServerURL != old.ServerURL {
			return nil, httperror.BadRequest("Create a new credential for a different server", nil)
		}
		out.verify = testing || p.Token != "" || c.Username != old.Username || !slices.Equal(c.Scopes, old.Scopes) || c.ExpiresAt != old.ExpiresAt
		if out.verify && p.RepoURL == "" {
			out.targets, err = h.db.Source().ReadAll(user, linked(p.ID))
			if err != nil {
				return nil, h.failure(err)
			}
		}
		if out.verify && p.Token == "" {
			if testing && p.RepoURL != "" {
				if err := old.CheckURL(p.RepoURL, false); err != nil {
					return nil, httperror.BadRequest("Repository outside stored credential policy", err)
				}
			}
			out.token, err = h.store.Token(old)
			if err != nil {
				return nil, h.failure(err)
			}
		}
	}
	if (out.verify && strings.TrimSpace(out.token) == "") || strings.ContainsFunc(out.token, unicode.IsControl) {
		return nil, httperror.BadRequest("Enter a valid personal access token", nil)
	}
	if p.RepoURL != "" && p.SourceID == 0 {
		if err := c.CheckURL(p.RepoURL, false); err != nil {
			return nil, httperror.BadRequest("Invalid test repository", err)
		}
		normalized, err := gittypes.NormalizeURL(p.RepoURL)
		if err != nil {
			return nil, httperror.BadRequest("Invalid test repository", err)
		}
		out.targets = []portainer.Source{{Git: &gittypes.GitSource{URL: normalized}}}
	}
	return out, nil
}

type checkResult struct {
	SourceID portainer.SourceID `json:"sourceId"`
	URL      string             `json:"url"`
	Success  bool               `json:"success"`
	Error    string             `json:"error,omitempty"`
}

type report struct {
	Success bool          `json:"success"`
	Results []checkResult `json:"results"`
}

// Validation always uses a fresh Git request. Keep network I/O outside database
// transactions and never include a provider's raw response in the result.
func (h *Handler) validate(ctx context.Context, ch *change, inUse map[string]portainer.SourceID) report {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	result := report{Success: true, Results: make([]checkResult, len(ch.targets))}
	var group errgroup.Group
	group.SetLimit(4)
	for i, s := range ch.targets {
		item := &result.Results[i]
		item.SourceID = s.ID
		item.URL = gittypes.SanitizeURL(s.Git.URL)
		if err := ch.next.CheckURL(s.Git.URL, s.Git.TLSSkipVerify); err != nil {
			item.Error = err.Error()
			continue
		}
		if inUse != nil {
			url, _ := gittypes.NormalizeURL(s.Git.URL)
			if other, ok := inUse[url]; ok && other != s.ID {
				item.Error = "Another source for this repository uses the same credential"
				continue
			}
			inUse[url] = s.ID
		}
		group.Go(func() error {
			check, stop := context.WithTimeout(ctx, 15*time.Second)
			defer stop()
			_, err := h.git.ListRefs(check, s.Git.URL, ch.next.Username, ch.token, true, false)
			item.Success = err == nil && check.Err() == nil
			if !item.Success {
				item.Error = "Git read check failed. Verify the repository URL, token permissions and TLS certificate."
			}
			return nil
		})
	}
	_ = group.Wait()
	for _, r := range result.Results {
		result.Success = result.Success && r.Success
	}
	return result
}

func event(user source.UserContext, action string) cred.Event {
	return cred.Event{Action: action, UserID: user.ID(), Timestamp: time.Now().Unix()}
}

// @id GitOpsCredentialTest
// @summary Test a Git credential against target repositories
// @description Runs a live Git read check without persisting changes to the credential.
// @description **Access policy**: administrator
// @tags gitops
// @security ApiKeyAuth
// @security jwt
// @accept json
// @produce json
// @param body body payload true "Git credential test payload"
// @success 200 {object} report
// @failure 400 "Invalid credential or repository"
// @failure 403 "Access denied"
// @failure 404 "Credential or source not found"
// @failure 409 "Credential changed"
// @failure 500 "Server error"
// @router /gitops/credentials/test [post]
func (h *Handler) test(w http.ResponseWriter, r *http.Request, user source.UserContext, _ int) *httperror.HandlerError {
	var p payload
	if err := decode(w, r, &p); err != nil {
		return err
	}
	ch, err := h.prepare(user, p, true)
	if err != nil {
		return err
	}
	if len(ch.targets) == 0 {
		return httperror.BadRequest("Enter a repository URL to test", nil)
	}
	result := h.validate(r.Context(), ch, nil)
	if p.ID != 0 {
		action := "Connection test passed"
		if !result.Success {
			action = "Connection test failed"
		}
		if err := h.db.Connection().UpdateTx(func(tx portainer.Transaction) error {
			return h.store.RecordEvent(tx, p.ID, event(user, action))
		}); err != nil {
			return h.failure(err)
		}
	}
	return response.JSON(w, result)
}
