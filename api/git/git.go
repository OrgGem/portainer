package git

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/portainer/portainer/api/filesystem"
	gittypes "github.com/portainer/portainer/api/git/types"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/osfs"
	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/cache"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/format/pktline"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/transport"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"
	gogitfs "github.com/go-git/go-git/v5/storage/filesystem"
	"github.com/go-git/go-git/v5/storage/memory"
	"github.com/pkg/errors"
	"github.com/rs/zerolog/log"
)

// noSymlinkFS wraps a billy.Filesystem and rejects symlink creation to prevent
// symlink traversal attacks from untrusted git repositories
type noSymlinkFS struct {
	billy.Filesystem
}

func (fs noSymlinkFS) Symlink(_, _ string) error {
	return gittypes.ErrSymlinkDetected
}

// NewNoSymlinkFS wraps fs and rejects any symlink creation
func NewNoSymlinkFS(fs billy.Filesystem) billy.Filesystem {
	return noSymlinkFS{fs}
}

type gitClient struct {
	preserveGitDirectory bool
}

func NewGitClient(preserveGitDir bool) *gitClient {
	return &gitClient{
		preserveGitDirectory: preserveGitDir,
	}
}

type checkoutHashKey struct{}

// WithCheckoutHash lets a caller observe the exact checkout before Download
// removes .git. Read the result only after the synchronous clone returns.
// Providers without a local Git checkout leave the hash empty.
func WithCheckoutHash(ctx context.Context) (context.Context, *string) {
	hash := new(string)
	return context.WithValue(ctx, checkoutHashKey{}, hash), hash
}

func dotGitFallbackURL(rawURL string) (string, bool) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", false
	}
	if u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
		return "", false
	}
	trimmed := strings.TrimRight(u.Path, "/")
	if trimmed == "" || strings.HasSuffix(trimmed, ".git") {
		return "", false
	}
	u.Path = trimmed + ".git"
	return u.String(), true
}

func unwrapGitError(err error) error {
	for err != nil {
		var unexpected *plumbing.UnexpectedError
		if errors.As(err, &unexpected) && unexpected.Err != nil {
			err = unexpected.Err
			continue
		}
		var permanent *plumbing.PermanentError
		if errors.As(err, &permanent) && permanent.Err != nil {
			err = permanent.Err
			continue
		}
		return err
	}
	return nil
}

// shouldRetryWithDotGit returns true when a Git HTTP operation against a
// normalized non-.git repository URL failed in a way that commonly occurs on
// Git servers requiring a ".git" suffix (e.g. 404, web-route 401/403, blocked
// redirect to a login/canonical page, unexpected HTTP status, or HTML response
// instead of Git smart-HTTP pkt-line). Network, DNS, TLS, SSRF, and context
// failures are never retried.
func shouldRetryWithDotGit(ctx context.Context, rawErr error) bool {
	if rawErr == nil || (ctx != nil && ctx.Err() != nil) {
		return false
	}
	unwrapped := unwrapGitError(rawErr)
	if errors.Is(unwrapped, context.Canceled) || errors.Is(unwrapped, context.DeadlineExceeded) {
		return false
	}
	var certErr *tls.CertificateVerificationError
	if errors.As(unwrapped, &certErr) {
		return false
	}
	if errors.Is(unwrapped, gittypes.ErrSymlinkDetected) ||
		errors.Is(unwrapped, plumbing.ErrReferenceNotFound) ||
		errors.Is(unwrapped, transport.ErrEmptyRemoteRepository) {
		return false
	}
	var opErr *net.OpError
	var dnsErr *net.DNSError
	if errors.As(unwrapped, &opErr) || errors.As(unwrapped, &dnsErr) {
		return false
	}
	var httpErr *githttp.Err
	if errors.As(unwrapped, &httpErr) {
		if httpErr.Response != nil {
			switch httpErr.Response.StatusCode {
			case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
				return false
			}
		}
		return true
	}
	if strings.Contains(unwrapped.Error(), "ssrf:") {
		return false
	}
	if errors.Is(unwrapped, transport.ErrRepositoryNotFound) ||
		errors.Is(unwrapped, transport.ErrAuthenticationRequired) ||
		errors.Is(unwrapped, transport.ErrAuthorizationFailed) ||
		errors.Is(unwrapped, errAuthenticatedGitRedirect) ||
		errors.Is(unwrapped, pktline.ErrInvalidPktLen) ||
		errors.Is(unwrapped, packp.ErrEmptyInput) {
		return true
	}
	var unexpectedData *packp.ErrUnexpectedData
	return errors.As(unwrapped, &unexpectedData)
}

func selectGitError(primaryRaw, fallbackRaw error) error {
	primary := checkGitError(primaryRaw)
	fallback := checkGitError(fallbackRaw)
	if (errors.Is(primary, gittypes.ErrAuthenticationFailure) || errors.Is(primary, gittypes.ErrAuthorizationFailure)) &&
		errors.Is(fallback, gittypes.ErrIncorrectRepositoryURL) {
		return primary
	}
	if !errors.Is(fallback, gittypes.ErrRepositoryUnreachable) {
		return fallback
	}
	return primary
}

func (c *gitClient) cloneToDisk(ctx context.Context, dst string, opt *git.CloneOptions) (*git.Repository, error) {
	wt := NewNoSymlinkFS(osfs.New(dst))
	dot := osfs.New(filesystem.JoinPaths(dst, ".git"))
	storer := gogitfs.NewStorage(dot, cache.NewObjectLRU(0))
	return git.CloneContext(ctx, storer, wt, opt)
}

func (c *gitClient) Download(ctx context.Context, dst string, opt *git.CloneOptions) error {
	resolved, err := filepath.EvalSymlinks(dst)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return errors.Wrap(err, "failed to resolve destination path")
	}
	if err == nil {
		dst = resolved
	}

	repo, err := c.cloneToDisk(ctx, dst, opt)
	if err != nil {
		if opt != nil && shouldRetryWithDotGit(ctx, err) {
			if fallbackURL, ok := dotGitFallbackURL(opt.URL); ok {
				_ = os.RemoveAll(filesystem.JoinPaths(dst, ".git"))
				retryOpt := *opt
				retryOpt.URL = fallbackURL
				var retryErr error
				repo, retryErr = c.cloneToDisk(ctx, dst, &retryOpt)
				if retryErr != nil {
					return selectGitError(err, retryErr)
				}
				err = nil
			}
		}
		if err != nil {
			return checkGitError(err)
		}
	}

	if hash, ok := ctx.Value(checkoutHashKey{}).(*string); ok {
		head, err := repo.Head()
		if err != nil {
			return err
		}
		*hash = head.Hash().String()
	}
	if c.preserveGitDirectory {
		return nil
	}

	if err := os.RemoveAll(filesystem.JoinPaths(dst, ".git")); err != nil {
		log.Error().Err(err).Msg("failed to remove .git directory")
	}

	return nil
}

func listRemoteRefs(ctx context.Context, repositoryUrl string, opt *git.ListOptions) ([]*plumbing.Reference, error) {
	remote := git.NewRemote(memory.NewStorage(), &config.RemoteConfig{
		Name: "origin",
		URLs: []string{repositoryUrl},
	})
	refs, err := remote.ListContext(ctx, opt)
	if err != nil {
		if shouldRetryWithDotGit(ctx, err) {
			if fallbackURL, ok := dotGitFallbackURL(repositoryUrl); ok {
				fallbackRemote := git.NewRemote(memory.NewStorage(), &config.RemoteConfig{
					Name: "origin",
					URLs: []string{fallbackURL},
				})
				retryRefs, retryErr := fallbackRemote.ListContext(ctx, opt)
				if retryErr == nil {
					return retryRefs, nil
				}
				return nil, selectGitError(err, retryErr)
			}
		}
		return nil, checkGitError(err)
	}
	return refs, nil
}

func (c *gitClient) LatestCommitID(ctx context.Context, repositoryUrl, referenceName string, opt *git.ListOptions) (string, error) {
	refs, err := listRemoteRefs(ctx, repositoryUrl, opt)
	if err != nil {
		return "", err
	}

	if referenceName == "" {
		for _, ref := range refs {
			if strings.EqualFold(ref.Name().String(), "HEAD") {
				referenceName = ref.Target().String()
			}
		}
	}

	for _, ref := range refs {
		if strings.EqualFold(ref.Name().String(), referenceName) {
			return ref.Hash().String(), nil
		}
	}

	return "", errors.Errorf("could not find ref %q in the repository", referenceName)
}

func (c *gitClient) ListRefs(ctx context.Context, repositoryUrl string, opt *git.ListOptions) ([]string, error) {
	refs, err := listRemoteRefs(ctx, repositoryUrl, opt)
	if err != nil {
		return nil, err
	}

	var ret []string
	for _, ref := range refs {
		if ref.Name().String() == "HEAD" {
			continue
		}

		ret = append(ret, ref.Name().String())
	}

	return ret, nil
}

// listFiles list all filenames under the specific repository
func (c *gitClient) ListFiles(ctx context.Context, dirOnly bool, opt *git.CloneOptions) ([]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	repo, err := git.CloneContext(ctx, memory.NewStorage(), nil, opt)
	if err != nil {
		if opt != nil && shouldRetryWithDotGit(ctx, err) {
			if fallbackURL, ok := dotGitFallbackURL(opt.URL); ok {
				retryOpt := *opt
				retryOpt.URL = fallbackURL
				var retryErr error
				repo, retryErr = git.CloneContext(ctx, memory.NewStorage(), nil, &retryOpt)
				if retryErr != nil {
					return nil, selectGitError(err, retryErr)
				}
				err = nil
			}
		}
		if err != nil {
			return nil, checkGitError(err)
		}
	}

	head, err := repo.Head()
	if err != nil {
		return nil, err
	}

	commit, err := repo.CommitObject(head.Hash())
	if err != nil {
		return nil, err
	}

	tree, err := commit.Tree()
	if err != nil {
		return nil, err
	}

	var allPaths []string

	w := object.NewTreeWalker(tree, true, nil)
	defer w.Close()

	for {
		name, entry, err := w.Next()
		if err != nil {
			break
		}

		isDir := entry.Mode == filemode.Dir
		if dirOnly == isDir {
			allPaths = append(allPaths, name)
		}
	}

	return allPaths, nil
}

// checkGitError turns a go-git failure into an error that is safe to return to
// API callers. go-git appends the remote's response body to its HTTP 401, 403
// and 404 errors, and dial and DNS errors describe the server's network, so the
// original is only logged.
func checkGitError(err error) error {
	errMsg := err.Error()
	var certErr *tls.CertificateVerificationError

	switch {
	case errors.Is(err, transport.ErrAuthenticationRequired), strings.HasPrefix(errMsg, "authentication required"):
		return gittypes.ErrAuthenticationFailure
	case errors.Is(err, transport.ErrAuthorizationFailed), strings.HasPrefix(errMsg, "authorization failed"):
		return gittypes.ErrAuthorizationFailure
	case errors.Is(err, transport.ErrRepositoryNotFound), strings.Contains(errMsg, "repository not found"):
		return gittypes.ErrIncorrectRepositoryURL
	case errors.As(err, &certErr):
		return gittypes.ErrTLSVerificationFailure
	}

	safeErr := ClientError(err)
	if errors.Is(safeErr, gittypes.ErrRepositoryUnreachable) {
		// Provider errors can contain echoed authorization data.
		log.Warn().Err(safeErr).Str("context", "gitClient").Msg("Git operation failed")
	}

	return safeErr
}
