package gittypes

import "errors"

// CredentialResolver is attached only by the server and only for a bound Source.
// It must authorize the actual Git destination before returning any secret.
type CredentialResolver func(repositoryURL string, tlsSkipVerify bool) (string, string, error)

func NewCredentialReference(id int, version uint64, username string, resolve CredentialResolver) *GitAuthentication {
	return &GitAuthentication{GitCredentialID: id, GitCredentialVersion: version, Username: username, resolver: &resolve}
}

// ResolveCredentials is the last step before calling Git. A serialized ID alone
// is never sufficient authority to obtain a token or to fall back to anonymous Git.
func ResolveCredentials(auth *GitAuthentication, repositoryURL string, tlsSkipVerify bool) (string, string, error) {
	if auth == nil {
		return "", "", nil
	}
	if auth.GitCredentialID == 0 {
		return auth.Username, auth.Password, nil
	}
	if auth.GitCredentialID < 0 || auth.resolver == nil || *auth.resolver == nil || auth.Password != "" {
		return "", "", errors.New("saved Git credential is unavailable")
	}
	return (*auth.resolver)(repositoryURL, tlsSkipVerify)
}

// Equal compares persisted authentication and the credential version, ignoring
// the runtime resolver which is reattached on every read.
func (a *GitAuthentication) Equal(b *GitAuthentication) bool {
	if a == nil || b == nil {
		return a == b
	}
	x, y := *a, *b
	x.resolver, y.resolver = nil, nil
	return x == y
}

// SameConnection detects changes made while a Git request was in flight.
func (a *GitSource) SameConnection(b *GitSource) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.URL == b.URL && a.TLSSkipVerify == b.TLSSkipVerify && a.Authentication.Equal(b.Authentication)
}
