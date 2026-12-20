package git

import (
	"context"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	gittypes "github.com/portainer/portainer/api/git/types"
	"github.com/portainer/portainer/pkg/libhttp/ssrf"
)

// CheckoutForReview returns the actual checkout ID, never a separately
// resolved branch tip. The caller owns a new empty directory.
func CheckoutForReview(ctx context.Context, dir string, cfg *gittypes.RepoConfig) (string, error) {
	if err := ssrf.CheckURL(ctx, cfg.URL); err != nil {
		return "", err
	}
	user, password, err := gittypes.ResolveCredentials(cfg.Authentication, cfg.URL, cfg.TLSSkipVerify)
	if err != nil {
		return "", err
	}
	opts := &git.CloneOptions{
		URL: cfg.URL, ReferenceName: plumbing.ReferenceName(cfg.ReferenceName),
		Depth: 1, SingleBranch: true, Tags: git.NoTags, InsecureSkipTLS: cfg.TLSSkipVerify,
	}
	if auth := GetBasicAuth(user, password); auth != nil {
		opts.Auth = auth
	}
	ctx, hash := WithCheckoutHash(ctx)
	if err := NewGitClient(false).Download(ctx, dir, opts); err != nil {
		return "", err
	}
	return *hash, nil
}
