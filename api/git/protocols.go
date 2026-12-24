package git

import (
	"errors"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/go-git/go-git/v5/plumbing/transport/client"
	"github.com/go-git/go-git/v5/plumbing/transport/git"
	gogithttp "github.com/go-git/go-git/v5/plumbing/transport/http"
	"github.com/go-git/go-git/v5/plumbing/transport/ssh"
)

var errAuthenticatedGitRedirect = errors.New("authenticated Git redirects are disabled, use the canonical repository URL")

func InstallSSRFProtocols() {
	gogithttp.DefaultClient = gogithttp.NewClient(&http.Client{Transport: http.DefaultTransport, CheckRedirect: CheckGitRedirect})
	registerSSHSSRFDialer()

	client.InstallProtocol("git", NewSSRFGitTransport(git.DefaultClient))
	client.InstallProtocol("ssh", NewSSRFGitTransport(ssh.DefaultClient))
	client.InstallProtocol("http", NewSSRFGitTransport(gogithttp.DefaultClient))
	client.InstallProtocol("https", NewSSRFGitTransport(gogithttp.DefaultClient))
	client.InstallProtocol("file", nil)
}

func canonicalHTTPSOrigin(u *url.URL) (string, bool) {
	if u == nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil || u.Host == "" {
		return "", false
	}
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port := u.Port(); port != "" && port != "443" {
		host += ":" + port
	}
	return host, true
}

func isCanonicalDotGitInfoRefsRedirect(from, to *url.URL) bool {
	fromOrigin, okFrom := canonicalHTTPSOrigin(from)
	toOrigin, okTo := canonicalHTTPSOrigin(to)
	if !okFrom || !okTo || fromOrigin != toOrigin {
		return false
	}
	if from.RawQuery != to.RawQuery || from.Fragment != "" || to.Fragment != "" {
		return false
	}
	repo, ok := strings.CutSuffix(from.Path, "/info/refs")
	if !ok || repo == "" || !strings.HasPrefix(repo, "/") || strings.HasSuffix(repo, "/") || strings.HasSuffix(repo, ".git") || path.Clean(repo) != repo {
		return false
	}
	if to.Path != repo+".git/info/refs" {
		return false
	}
	escapedRepo, ok := strings.CutSuffix(from.EscapedPath(), "/info/refs")
	if !ok || escapedRepo == "" || strings.HasSuffix(escapedRepo, "/") || strings.HasSuffix(escapedRepo, ".git") {
		return false
	}
	return to.EscapedPath() == escapedRepo+".git/info/refs"
}

// CheckGitRedirect keeps authentication on the exact repository that was
// authorized. Even an on-host redirect can leave the permitted namespace.
func CheckGitRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("too many Git redirects")
	}
	if req.Header.Get("Authorization") != "" || (len(via) > 0 && via[0].Header.Get("Authorization") != "") {
		// Sources are normalized without .git. Some servers canonicalize
		// GET <repo>/info/refs by adding that suffix. Permit that one exact
		// rewrite without changing origin, scheme, query or any path segment.
		if len(via) == 1 && req.Method == http.MethodGet && via[0].Method == req.Method {
			if isCanonicalDotGitInfoRefsRedirect(via[0].URL, req.URL) {
				return nil
			}
		}
		return errAuthenticatedGitRedirect
	}
	return nil
}
