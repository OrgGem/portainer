package git

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/format/pktline"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/transport"
	"github.com/go-git/go-git/v5/plumbing/transport/client"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"
	gittypes "github.com/portainer/portainer/api/git/types"
	"github.com/stretchr/testify/require"
)

func TestDotGitFallbackURL(t *testing.T) {
	t.Parallel()

	valid := map[string]string{
		"https://git.example.com/org/repo":       "https://git.example.com/org/repo.git",
		"https://git.example.com/org/repo/":      "https://git.example.com/org/repo.git",
		"https://git.example.com:8443/a/b/c":     "https://git.example.com:8443/a/b/c.git",
		"http://git.internal.local/team/project": "http://git.internal.local/team/project.git",
	}
	for input, want := range valid {
		got, ok := dotGitFallbackURL(input)
		require.True(t, ok, input)
		require.Equal(t, want, got, input)
	}

	skip := []string{
		"https://git.example.com/org/repo.git",
		"https://git.example.com/org/repo.git/",
		"https://git.example.com",
		"https://git.example.com/",
		"https://git.example.com/org/repo?ref=main",
		"https://git.example.com/org/repo#main",
		"ssh://git@github.com/org/repo",
		"git://github.com/org/repo",
		"/tmp/local/repo",
	}
	for _, input := range skip {
		got, ok := dotGitFallbackURL(input)
		require.False(t, ok, input)
		require.Empty(t, got, input)
	}
}

func TestShouldRetryWithDotGit(t *testing.T) {
	t.Parallel()

	for _, err := range []error{
		transport.ErrRepositoryNotFound,
		transport.ErrAuthenticationRequired,
		transport.ErrAuthorizationFailed,
		errAuthenticatedGitRedirect,
		pktline.ErrInvalidPktLen,
		packp.ErrEmptyInput,
		packp.NewErrUnexpectedData("html", []byte("<html>")),
		plumbing.NewUnexpectedError(&githttp.Err{Response: &http.Response{
			StatusCode: http.StatusMethodNotAllowed,
			Request:    httptest.NewRequest(http.MethodGet, "https://git.example.com/org/repo/info/refs", nil),
		}}),
	} {
		require.True(t, shouldRetryWithDotGit(t.Context(), err), "expected retry for %v", err)
	}

	for _, err := range []error{
		nil,
		context.Canceled,
		context.DeadlineExceeded,
		&tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}},
		gittypes.ErrSymlinkDetected,
		plumbing.ErrReferenceNotFound,
		transport.ErrEmptyRemoteRepository,
		errors.New("ssrf: destination 127.0.0.1 is not in the allowlist"),
		&net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")},
		&net.DNSError{Err: "no such host", Name: "git.invalid"},
		plumbing.NewUnexpectedError(&githttp.Err{Response: &http.Response{
			StatusCode: http.StatusTooManyRequests,
			Request:    httptest.NewRequest(http.MethodGet, "https://git.example.com/org/repo/info/refs", nil),
		}}),
		plumbing.NewUnexpectedError(&githttp.Err{Response: &http.Response{
			StatusCode: http.StatusServiceUnavailable,
			Request:    httptest.NewRequest(http.MethodGet, "https://git.example.com/org/repo/info/refs", nil),
		}}),
	} {
		require.False(t, shouldRetryWithDotGit(t.Context(), err), "must not retry for %v", err)
	}

	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	require.False(t, shouldRetryWithDotGit(canceledCtx, transport.ErrRepositoryNotFound))
}

func smartInfoRefsPayload(commitHash, refName string) string {
	var b strings.Builder
	enc := pktline.NewEncoder(&b)
	_ = enc.EncodeString("# service=git-upload-pack\n")
	_ = enc.Flush()
	_ = enc.EncodeString(fmt.Sprintf("%s %s\x00multi_ack thin-pack side-band\n", commitHash, refName))
	_ = enc.Flush()
	return b.String()
}

func TestGitClient_AutomaticDotGitFallbackOnListRefsAndLatestCommit(t *testing.T) {
	const commitHash = "68dcaa7bd452494043c64252ab90db0f98ecf8d2"
	const refName = "refs/heads/main"
	advBody := smartInfoRefsPayload(commitHash, refName)

	cases := []struct {
		name              string
		nonDotGitResponse func(w http.ResponseWriter, r *http.Request)
	}{
		{
			name: "404 without .git succeeds with .git",
			nonDotGitResponse: func(w http.ResponseWriter, _ *http.Request) {
				http.NotFound(w, nil)
			},
		},
		{
			name: "401 on web route without .git succeeds with .git",
			nonDotGitResponse: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte("web login required"))
			},
		},
		{
			name: "HTML 200 page without .git succeeds with .git",
			nonDotGitResponse: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				_, _ = w.Write([]byte("<!DOCTYPE html><html><body>Login</body></html>"))
			},
		},
		{
			name: "authenticated redirect to sign-in blocked by CheckGitRedirect retries with .git",
			nonDotGitResponse: func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, "/users/sign_in", http.StatusFound)
			},
		},
	}

	origHTTPProtocol := client.Protocols["http"]
	client.InstallProtocol("http", githttp.NewClient(&http.Client{
		Transport:     http.DefaultTransport,
		CheckRedirect: CheckGitRedirect,
	}))
	t.Cleanup(func() {
		client.InstallProtocol("http", origHTTPProtocol)
	})

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var paths []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				paths = append(paths, r.URL.Path)
				mu.Unlock()
				if r.URL.Path == "/org/repo.git/info/refs" {
					u, p, ok := r.BasicAuth()
					if !ok || u != "deployer" || p != "secret-pat" {
						w.WriteHeader(http.StatusUnauthorized)
						return
					}
					w.Header().Set("Content-Type", "application/x-git-upload-pack-advertisement")
					_, _ = w.Write([]byte(advBody))
					return
				}
				tc.nonDotGitResponse(w, r)
			}))
			t.Cleanup(srv.Close)

			client := NewGitClient(false)
			opts := &git.ListOptions{Auth: GetBasicAuth("deployer", "secret-pat")}

			refs, err := client.ListRefs(t.Context(), srv.URL+"/org/repo", opts)
			require.NoError(t, err)
			require.Equal(t, []string{refName}, refs)

			hash, err := client.LatestCommitID(t.Context(), srv.URL+"/org/repo", refName, opts)
			require.NoError(t, err)
			require.Equal(t, commitHash, hash)

			mu.Lock()
			gotPaths := append([]string(nil), paths...)
			mu.Unlock()
			require.Equal(t, []string{
				"/org/repo/info/refs",
				"/org/repo.git/info/refs",
				"/org/repo/info/refs",
				"/org/repo.git/info/refs",
			}, gotPaths)
		})
	}
}

func TestGitClient_DotGitFallbackErrorSelectionAndNoExtraCallForDotGit(t *testing.T) {
	t.Parallel()

	t.Run("404 without .git and 401 with .git surfaces authentication failure", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/org/repo.git/info/refs" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte("SECRET_BODY"))
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		t.Cleanup(srv.Close)

		_, err := NewGitClient(false).ListRefs(t.Context(), srv.URL+"/org/repo", &git.ListOptions{
			Auth: GetBasicAuth("user", "wrong"),
		})
		require.ErrorIs(t, err, gittypes.ErrAuthenticationFailure)
		require.NotContains(t, err.Error(), "SECRET_BODY")
	})

	t.Run("401 without .git and 404 with .git preserves authentication failure", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/org/repo/info/refs" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		t.Cleanup(srv.Close)

		_, err := NewGitClient(false).ListRefs(t.Context(), srv.URL+"/org/repo", &git.ListOptions{
			Auth: GetBasicAuth("user", "wrong"),
		})
		require.ErrorIs(t, err, gittypes.ErrAuthenticationFailure)
	})

	t.Run("URL already ending in .git only requests once", func(t *testing.T) {
		t.Parallel()
		var calls int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls++
			w.WriteHeader(http.StatusNotFound)
		}))
		t.Cleanup(srv.Close)

		_, err := NewGitClient(false).ListRefs(t.Context(), srv.URL+"/org/repo.git", &git.ListOptions{})
		require.ErrorIs(t, err, gittypes.ErrIncorrectRepositoryURL)
		require.Equal(t, 1, calls)
	})

	t.Run("untrusted TLS does not retry with .git", func(t *testing.T) {
		t.Parallel()
		var calls int
		tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls++
			w.WriteHeader(http.StatusNotFound)
		}))
		t.Cleanup(tlsSrv.Close)

		_, err := NewGitClient(false).ListRefs(t.Context(), tlsSrv.URL+"/org/repo", &git.ListOptions{})
		require.ErrorIs(t, err, gittypes.ErrTLSVerificationFailure)
		require.Zero(t, calls)
	})

	t.Run("Download and ListFiles also retry with .git on 404", func(t *testing.T) {
		t.Parallel()
		var mu sync.Mutex
		var paths []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			paths = append(paths, r.URL.Path)
			mu.Unlock()
			if r.URL.Path == "/org/repo.git/info/refs" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		t.Cleanup(srv.Close)

		client := NewGitClient(false)
		err := client.Download(t.Context(), t.TempDir(), &git.CloneOptions{URL: srv.URL + "/org/repo"})
		require.ErrorIs(t, err, gittypes.ErrAuthenticationFailure)

		_, err = client.ListFiles(t.Context(), false, &git.CloneOptions{URL: srv.URL + "/org/repo"})
		require.ErrorIs(t, err, gittypes.ErrAuthenticationFailure)

		mu.Lock()
		gotPaths := append([]string(nil), paths...)
		mu.Unlock()
		require.Equal(t, []string{
			"/org/repo/info/refs",
			"/org/repo.git/info/refs",
			"/org/repo/info/refs",
			"/org/repo.git/info/refs",
		}, gotPaths)
	})
}
