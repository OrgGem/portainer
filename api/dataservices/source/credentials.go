package source

import (
	"errors"
	"fmt"

	portainer "github.com/portainer/portainer/api"
	gittypes "github.com/portainer/portainer/api/git/types"
	"github.com/portainer/portainer/api/gitops/credentials"
)

var (
	ErrCredentialAccess  = errors.New("saved Git credential is unavailable or access is denied")
	ErrCredentialInvalid = errors.New("invalid saved Git credential binding")
)

// BindCredential authorizes a new destination (including unsaved connection tests).
func BindCredential(conn portainer.Connection, user UserContext, cfg *gittypes.GitSource, id int) error {
	return conn.ViewTx(func(tx portainer.Transaction) error {
		return bindCredential(credentials.New(conn), tx, user, cfg, id)
	})
}

func bindCredential(store *credentials.Store, tx portainer.Transaction, user UserContext, cfg *gittypes.GitSource, id int) error {
	if id <= 0 || cfg == nil {
		return ErrCredentialInvalid
	}
	c, err := store.Read(tx, id)
	if err != nil || !c.CanUse(user) {
		return ErrCredentialAccess
	}
	if err := c.CheckURL(cfg.URL, cfg.TLSSkipVerify); err != nil {
		return fmt.Errorf("%w: %w", ErrCredentialInvalid, err)
	}
	cfg.Authentication = reference(store, c, cfg.URL)
	return nil
}

// A Source grant authorizes use of one repository, not the entire credential.
// Resolve only at the Git call site, using the same version as the Source read.
func reference(store *credentials.Store, c *credentials.Credential, boundURL string) *gittypes.GitAuthentication {
	bound, bindErr := gittypes.NormalizeURL(boundURL)
	return gittypes.NewCredentialReference(c.ID, c.Version, c.Username, func(repo string, skipTLS bool) (string, string, error) {
		if err := c.CheckURL(repo, skipTLS); err != nil {
			return "", "", err
		}
		actual, err := gittypes.NormalizeURL(repo)
		if err != nil || bindErr != nil || actual != bound {
			return "", "", ErrCredentialInvalid
		}
		token, err := store.Token(c)
		if err != nil {
			return "", "", err
		}
		return c.Username, token, nil
	})
}

func credentialID(src *portainer.Source) int {
	if src == nil || src.Git == nil || src.Git.Authentication == nil {
		return 0
	}
	return src.Git.Authentication.GitCredentialID
}

func (service ServiceTx) prepareCredential(user UserContext, src, previous *portainer.Source) error {
	id := credentialID(src)
	if id == 0 {
		return nil
	}
	if src.Git.Authentication.Password != "" || src.Type != portainer.SourceTypeGit {
		return ErrCredentialInvalid
	}
	if previous == nil && !user.IsAdmin() && src.Public {
		return ErrCredentialAccess
	}
	if id == credentialID(previous) && src.Git.URL == previous.Git.URL && src.Git.TLSSkipVerify == previous.Git.TLSSkipVerify {
		return nil
	}
	return bindCredential(credentials.New(service.base.Connection), service.base.Tx, user, src.Git, id)
}

// Keep unavailable and expired bindings visible for repair. A missing resolver
// fails closed in ResolveCredentials, including for background operations.
func (service ServiceTx) attachCredential(src *portainer.Source) {
	id := credentialID(src)
	if id == 0 {
		return
	}
	store := credentials.New(service.base.Connection)
	c, err := store.Read(service.base.Tx, id)
	if err != nil {
		src.Git.Authentication = &gittypes.GitAuthentication{GitCredentialID: id}
		return
	}
	src.Git.Authentication = reference(store, c, src.Git.URL)
}

func storedSource(src *portainer.Source) *portainer.Source {
	id := credentialID(src)
	if id == 0 {
		return src
	}
	out, cfg := *src, *src.Git
	cfg.Authentication = &gittypes.GitAuthentication{GitCredentialID: id}
	out.Git = &cfg
	return &out
}
