package git

import (
	"errors"
	"net/http"
	"strings"

	"github.com/go-git/go-git/v5/plumbing/transport/client"
	"github.com/go-git/go-git/v5/plumbing/transport/git"
	gogithttp "github.com/go-git/go-git/v5/plumbing/transport/http"
	"github.com/go-git/go-git/v5/plumbing/transport/ssh"
)

func InstallSSRFProtocols() {
	gogithttp.DefaultClient = gogithttp.NewClient(&http.Client{Transport: http.DefaultTransport, CheckRedirect: CheckGitRedirect})
	registerSSHSSRFDialer()

	client.InstallProtocol("git", NewSSRFGitTransport(git.DefaultClient))
	client.InstallProtocol("ssh", NewSSRFGitTransport(ssh.DefaultClient))
	client.InstallProtocol("http", NewSSRFGitTransport(gogithttp.DefaultClient))
	client.InstallProtocol("https", NewSSRFGitTransport(gogithttp.DefaultClient))
	client.InstallProtocol("file", nil)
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
		if len(via) == 1 && req.Method == http.MethodGet && via[0].Method == req.Method && via[0].URL.Scheme == "https" {
			expected := *via[0].URL
			if repo, ok := strings.CutSuffix(expected.Path, "/info/refs"); ok && !strings.HasSuffix(repo, ".git") {
				expected.Path = repo + ".git/info/refs"
				if req.URL.String() == expected.String() {
					return nil
				}
			}
		}
		return errors.New("authenticated Git redirects are disabled, use the canonical repository URL")
	}
	return nil
}
