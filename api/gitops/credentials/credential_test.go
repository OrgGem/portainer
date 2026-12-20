package credentials

import (
	"strings"
	"testing"
	"time"

	portainer "github.com/portainer/portainer/api"
)

type testUser struct {
	id    portainer.UserID
	admin bool
	teams []portainer.TeamMembership
}

func (u testUser) ID() portainer.UserID                        { return u.id }
func (u testUser) IsAdmin() bool                               { return u.admin }
func (u testUser) TeamMemberships() []portainer.TeamMembership { return u.teams }

func TestCanUse(t *testing.T) {
	c := sample()
	if c.CanUse(nil) || c.CanUse(testUser{id: 1}) || !c.CanUse(testUser{admin: true}) {
		t.Fatal("empty ACL must allow only admins")
	}
	c.UserAccesses = []portainer.UserID{2}
	c.TeamAccesses = []portainer.TeamID{5}
	if !c.CanUse(testUser{id: 2}) || !c.CanUse(testUser{id: 3, teams: []portainer.TeamMembership{{TeamID: 5}}}) ||
		c.CanUse(testUser{id: 5, teams: []portainer.TeamMembership{{TeamID: 2}}}) {
		t.Fatal("user and team grants must be checked separately")
	}
}

func TestCheckURL(t *testing.T) {
	c := sample()
	c.Scopes = []string{"Org/Repo.git", "group/subgroup/"}
	c.ExpiresAt = time.Now().UTC().Format(time.DateOnly)
	must(t, c.Validate())
	if c.ServerURL != "https://git.example.org" || c.Scopes[0] != "Org/Repo" || c.Scopes[1] != "group/subgroup" {
		t.Fatal("server or scope normalization failed")
	}
	for _, repo := range []string{"https://GIT.example.org:443/Org/Repo.git", "https://git.example.org/Org/Repo", "https://git.example.org/group/subgroup/component.git/"} {
		must(t, c.CheckURL(repo, false))
		if c.CheckURL(repo, true) == nil {
			t.Errorf("TLS bypass accepted for %s", repo)
		}
	}
	for _, repo := range []string{"http://git.example.org/Org/Repo", "https://git.example.org:444/Org/Repo",
		"https://git.example.org./Org/Repo", "https://git.example.org.other/Org/Repo",
		"https://git.example.org@evil.org/Org/Repo", "https://user:token@git.example.org/Org/Repo",
		"https://git.example.org/Org/Repo.git?ref=v1", "https://git.example.org/Org/Repo#main",
		"https://git.example.org/Org/RepoToo", "https://git.example.org/org/Repo",
		"https://git.example.org/group/subgroup2/project", "https://git.example.org/group/subgroup/../private",
		"https://git.example.org/group/subgroup/%2e%2e/private", "https://git.example.org/group/subgroup/a%2Fb",
		"https://git.example.org/group/subgroup//project", "https://git.example.org/group/subgroup/a\\b"} {
		if err := c.CheckURL(repo, false); err == nil || strings.Contains(err.Error(), repo) {
			t.Errorf("unsafe handling for %s", repo)
		}
	}
	c.Scopes = nil
	must(t, c.CheckURL("https://git.example.org/any/other", false))
	c.ExpiresAt = time.Now().UTC().AddDate(0, 0, -1).Format(time.DateOnly)
	if c.CheckURL("https://git.example.org/any/other", false) == nil {
		t.Fatal("expired credential accepted")
	}
}

func TestValidation(t *testing.T) {
	for _, server := range []string{"", "git.example.org", "http://git.example.org", "https://git.example.org/base", "https://foo:65536", "https://user:token@git.example.org", "https://example.org#", "https://foo:", "https:///", "https://org.visualstudio.com"} {
		c := sample()
		c.ServerURL = server
		if c.Validate() == nil {
			t.Errorf("invalid server accepted: %s", server)
		}
	}
	for _, scope := range []string{"", "/", "group//project", "foo/..", "../private", "*", "org/%2F", "org/name?query", "org/repo.git.git"} {
		c := sample()
		c.Scopes = []string{scope}
		if c.Validate() == nil {
			t.Errorf("invalid scope accepted: %s", scope)
		}
	}
	c := sample()
	c.ServerURL = "https://[2001:db8::1]:8443/"
	must(t, c.Validate())
	must(t, c.CheckURL("https://[2001:db8::1]:8443/g/r", false))
	for _, change := range []func(*Credential){
		func(c *Credential) { c.Name = "  " },
		func(c *Credential) { c.Provider = "unknown" },
		func(c *Credential) { c.Username = "alice:secret" },
		func(c *Credential) { c.ExpiresAt = "2025-02-29" },
		func(c *Credential) { c.UserAccesses = []portainer.UserID{0} },
		func(c *Credential) { c.TeamAccesses = []portainer.TeamID{-1} },
	} {
		c := sample()
		change(c)
		if c.Validate() == nil {
			t.Errorf("invalid metadata accepted: %#v", c)
		}
	}
}
