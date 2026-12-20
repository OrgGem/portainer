// Package credentials stores reusable Git credentials and enforces their use policies.
package credentials

import (
	"errors"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
)

type Credential struct {
	ID           int                `json:"id"`
	Name         string             `json:"name"`
	Provider     string             `json:"provider"`
	ServerURL    string             `json:"serverUrl"`
	Username     string             `json:"username"`
	ExpiresAt    string             `json:"expiresAt"`
	Scopes       []string           `json:"scopes"`
	UserAccesses []portainer.UserID `json:"userAccesses"`
	TeamAccesses []portainer.TeamID `json:"teamAccesses"`
	Version      uint64             `json:"version"`
	History      []Event            `json:"history"`

	sealed []byte
}

type Event struct {
	Action    string           `json:"action"`
	UserID    portainer.UserID `json:"userId"`
	Timestamp int64            `json:"timestamp"`
}

// CanUse grants use of the token by the server, never access to the token itself.
// Credential administration is reserved for global administrators.
func (c *Credential) CanUse(ctx dataservices.SourceServiceUserContext) bool {
	if c == nil || ctx == nil {
		return false
	}
	if ctx.IsAdmin() {
		return true
	}
	if ctx.ID() <= 0 {
		return false
	}
	if slices.Contains(c.UserAccesses, ctx.ID()) {
		return true
	}
	for _, m := range ctx.TeamMemberships() {
		if m.TeamID > 0 && slices.Contains(c.TeamAccesses, m.TeamID) {
			return true
		}
	}
	return false
}

var (
	hostLabel   = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)
	pathSegment = regexp.MustCompile(`^[A-Za-z0-9_.+-]+$`)
	errOrigin   = errors.New("Git server must be an HTTPS origin without a path, credentials, query or fragment")
	errExpiry   = errors.New("Git credential expiry must be a date in YYYY-MM-DD format")
)

// splitURL rejects ambiguous URL spellings before matching scope. In particular,
// encoded separators or traversal must not change the path when parsed by Git.
func splitURL(raw string) (origin, path string, err error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Host == "" ||
		strings.ContainsAny(raw, "%?#\\") || strings.HasSuffix(u.Host, ":") {
		return "", "", errOrigin
	}
	host := u.Hostname()
	if ip, err := netip.ParseAddr(host); err == nil && ip.Is6() {
		if !strings.HasPrefix(u.Host, "[") {
			return "", "", errOrigin
		}
		host = "[" + ip.String() + "]"
	} else {
		if len(host) > 253 || strings.HasPrefix(u.Host, "[") {
			return "", "", errOrigin
		}
		for _, label := range strings.Split(host, ".") {
			if !hostLabel.MatchString(label) {
				return "", "", errOrigin
			}
		}
		host = strings.ToLower(host)
		// The Azure client rewrites this legacy host to a different origin.
		if strings.HasSuffix(host, ".visualstudio.com") {
			return "", "", errors.New("use https://dev.azure.com instead of a legacy Visual Studio host for saved Git credentials")
		}
	}
	if port := u.Port(); port != "" && port != "443" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 || port[0] == '0' {
			return "", "", errOrigin
		}
		host = net.JoinHostPort(strings.Trim(host, "[]"), port)
	}
	return "https://" + host, strings.TrimPrefix(u.Path, "/"), nil
}

func validPath(path string) bool {
	for _, segment := range strings.Split(path, "/") {
		if segment == "." || segment == ".." || !pathSegment.MatchString(segment) {
			return false
		}
	}
	return true
}

// Validate canonicalizes metadata before it is persisted.
func (c *Credential) Validate() error {
	if c == nil || c.ID < 0 {
		return errors.New("invalid Git credential")
	}
	c.Name = strings.TrimSpace(c.Name)
	c.Username = strings.TrimSpace(c.Username)
	if c.Name == "" || strings.ContainsFunc(c.Name, unicode.IsControl) {
		return errors.New("a Git credential name is required")
	}
	if c.Username == "" || strings.Contains(c.Username, ":") || strings.ContainsFunc(c.Username, unicode.IsControl) {
		return errors.New("a valid Git username is required")
	}
	c.Provider = strings.ToLower(strings.TrimSpace(c.Provider))
	switch c.Provider {
	case "github", "gitlab", "bitbucket", "gitea", "forgejo", "generic":
	default:
		return errors.New("unsupported Git provider")
	}
	origin, path, err := splitURL(strings.TrimSpace(c.ServerURL))
	if err != nil {
		return err
	}
	if path != "" {
		return errOrigin
	}
	c.ServerURL = origin
	if c.ExpiresAt != "" {
		if _, err := time.Parse(time.DateOnly, c.ExpiresAt); err != nil {
			return errExpiry
		}
	}
	if len(c.Scopes) > 0 {
		scopes := make([]string, 0, len(c.Scopes))
		for _, scope := range c.Scopes {
			scope = strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(scope), "/"), ".git")
			if !validPath(scope) || strings.HasSuffix(scope, ".git") {
				return errors.New("each Git scope must be a namespace or repository path")
			}
			if !slices.Contains(scopes, scope) {
				scopes = append(scopes, scope)
			}
		}
		c.Scopes = scopes
	}
	if len(c.UserAccesses) > 0 {
		users := make([]portainer.UserID, 0, len(c.UserAccesses))
		for _, id := range c.UserAccesses {
			if id <= 0 {
				return errors.New("invalid Git credential user ID")
			}
			if !slices.Contains(users, id) {
				users = append(users, id)
			}
		}
		c.UserAccesses = users
	}
	if len(c.TeamAccesses) > 0 {
		teams := make([]portainer.TeamID, 0, len(c.TeamAccesses))
		for _, id := range c.TeamAccesses {
			if id <= 0 {
				return errors.New("invalid Git credential team ID")
			}
			if !slices.Contains(teams, id) {
				teams = append(teams, id)
			}
		}
		c.TeamAccesses = teams
	}
	return nil
}

// CheckURL must run before resolving a token, including for unattended jobs.
// An empty scope list permits every repository at this exact origin.
func (c *Credential) CheckURL(repo string, skipTLS bool) error {
	if c == nil || skipTLS {
		return errors.New("saved Git credentials require verified HTTPS")
	}
	if c.ExpiresAt != "" {
		expiry, err := time.Parse(time.DateOnly, c.ExpiresAt)
		if err != nil {
			return errExpiry
		}
		if !time.Now().UTC().Before(expiry.AddDate(0, 0, 1)) {
			return errors.New("Git credential has expired")
		}
	}
	server, base, err := splitURL(c.ServerURL)
	if err != nil {
		return err
	}
	if base != "" {
		return errOrigin
	}
	origin, path, err := splitURL(repo)
	if err != nil || origin != server {
		return errors.New("repository must use the Git credential's HTTPS origin")
	}
	path = strings.TrimSuffix(strings.TrimSuffix(path, "/"), ".git")
	if !validPath(path) {
		return errors.New("invalid repository path for saved Git credentials")
	}
	if len(c.Scopes) == 0 {
		return nil
	}
	for _, scope := range c.Scopes {
		if path == scope || strings.HasPrefix(path, scope+"/") {
			return nil
		}
	}
	return errors.New("repository is outside the Git credential's allowed scopes")
}
