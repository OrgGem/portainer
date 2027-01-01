package git

import (
	"context"
	"io"
	"maps"
	"os"
	"runtime"
	"strings"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	gittypes "github.com/portainer/portainer/api/git/types"
	"github.com/portainer/portainer/pkg/libhttp/ssrf"

	"github.com/pkg/errors"
)

// CheckoutFiles holds Git blob IDs by slash-separated path for regular files
// in both commits. Removed is the subset of Previous absent from Next.
type CheckoutFiles struct {
	Previous, Next, Removed map[string]plumbing.Hash
}

// RemovedFiles returns the files that the commit from has and the commit to does
// not, by slash path, with the ID of their content at from. A stack folder that
// still has one of them with that content has what Git deleted.
//
// Nothing is fetched unless both are full commit IDs that differ.
func RemovedFiles(ctx context.Context, cfg *gittypes.RepoConfig, from, to string) (map[string]plumbing.Hash, error) {
	files, err := FilesBetween(ctx, cfg, from, to)
	return files.Removed, err
}

// FilesBetween reads both trees in one fetch so a checkout can distinguish a
// Git update from a new tracked file colliding with local bind mount data.
// Missing, invalid or identical commit IDs leave both trees unknown.
func FilesBetween(ctx context.Context, cfg *gittypes.RepoConfig, from, to string) (CheckoutFiles, error) {
	if !plumbing.IsHash(from) || !plumbing.IsHash(to) || strings.EqualFold(from, to) {
		return CheckoutFiles{}, nil
	}
	if IsAzureUrl(cfg.URL) {
		// go-git cannot fetch from Azure DevOps.
		return CheckoutFiles{}, errors.New("listing removed files is not supported for Azure DevOps")
	}
	if err := ssrf.CheckURL(ctx, cfg.URL); err != nil {
		return CheckoutFiles{}, err
	}
	user, password, err := gittypes.ResolveCredentials(cfg.Authentication, cfg.URL, cfg.TLSSkipVerify)
	if err != nil {
		return CheckoutFiles{}, err
	}
	options := git.FetchOptions{Tags: git.NoTags, InsecureSkipTLS: cfg.TLSSkipVerify}
	if auth := GetBasicAuth(user, password); auth != nil {
		options.Auth = auth
	}

	dir, err := os.MkdirTemp("", "portainer-git-")
	if err != nil {
		return CheckoutFiles{}, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	repo, err := git.PlainInit(dir, true)
	if err != nil {
		return CheckoutFiles{}, err
	}

	err = fetchCommits(ctx, repo, "origin", cfg.URL, options, from, to)
	if err != nil && shouldRetryWithDotGit(ctx, err) {
		if fallbackURL, ok := dotGitFallbackURL(cfg.URL); ok {
			if retryErr := fetchCommits(ctx, repo, "fallback", fallbackURL, options, from, to); retryErr != nil {
				return CheckoutFiles{}, selectGitError(err, retryErr)
			}
			err = nil
		}
	}
	if err != nil {
		return CheckoutFiles{}, checkGitError(err)
	}

	previous, err := commitFiles(repo, from)
	if err != nil {
		return CheckoutFiles{}, errors.WithMessage(err, "unable to read the deployed commit")
	}
	next, err := commitFiles(repo, to)
	if err != nil {
		return CheckoutFiles{}, errors.WithMessage(err, "unable to read the new commit")
	}
	removed := map[string]plumbing.Hash{}
	for name, id := range previous {
		if _, kept := next[name]; !kept {
			removed[name] = id
		}
	}
	// There, one file answers to both spellings of a name that only changed case.
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		lower := map[string]bool{}
		for name := range next {
			lower[strings.ToLower(name)] = true
		}
		maps.DeleteFunc(removed, func(name string, _ plumbing.Hash) bool { return lower[strings.ToLower(name)] })
	}
	return CheckoutFiles{Previous: previous, Next: next, Removed: removed}, nil
}

// fetchCommits asks for just the two commits. A server that only serves
// branches and tags has to send their history instead.
func fetchCommits(ctx context.Context, repo *git.Repository, remoteName, url string, options git.FetchOptions, from, to string) error {
	remote, err := repo.CreateRemote(&config.RemoteConfig{Name: remoteName, URLs: []string{url}})
	if err != nil {
		return err
	}

	exact := options
	exact.Depth = 1
	exact.RefSpecs = []config.RefSpec{
		config.RefSpec(from + ":refs/heads/from"),
		config.RefSpec(to + ":refs/heads/to"),
	}
	if err := remote.FetchContext(ctx, &exact); !errors.Is(err, git.ErrExactSHA1NotSupported) {
		return err
	}

	options.RefSpecs = []config.RefSpec{"+refs/heads/*:refs/remotes/all/*", "+refs/tags/*:refs/tags/*"}
	return remote.FetchContext(ctx, &options)
}

func commitFiles(repo *git.Repository, id string) (map[string]plumbing.Hash, error) {
	commit, err := repo.CommitObject(plumbing.NewHash(id))
	if err != nil {
		// An annotated tag may have been recorded in place of its commit.
		tag, tagErr := repo.TagObject(plumbing.NewHash(id))
		if tagErr != nil {
			return nil, err
		}
		if commit, err = tag.Commit(); err != nil {
			return nil, err
		}
	}
	tree, err := commit.Tree()
	if err != nil {
		return nil, err
	}

	walker := object.NewTreeWalker(tree, true, nil)
	defer walker.Close()
	files := map[string]plumbing.Hash{}
	for {
		name, entry, err := walker.Next()
		if errors.Is(err, io.EOF) {
			return files, nil
		}
		if err != nil {
			return nil, err
		}
		switch entry.Mode {
		case filemode.Regular, filemode.Executable, filemode.Deprecated:
			files[name] = entry.Hash
		}
	}
}
