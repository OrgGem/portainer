package git

import (
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/portainer/portainer/api/filesystem"
	gittypes "github.com/portainer/portainer/api/git/types"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/stretchr/testify/require"
)

func TestRemovedFiles(t *testing.T) {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	repo := filesystem.JoinPaths(root, "repo")
	require.NoError(t, os.MkdirAll(filesystem.JoinPaths(repo, "dir"), 0o700))
	git := func(args ...string) string {
		cmd := exec.Command(gitPath, append([]string{"-C", repo, "-c", "user.name=test", "-c", "user.email=test@example.com"}, args...)...)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
		return strings.TrimSpace(string(out))
	}
	write := func(name, content string) {
		require.NoError(t, os.WriteFile(filesystem.JoinPaths(repo, name), []byte(content), 0o600))
	}
	commit := func() string {
		git("add", "-A")
		git("commit", "-qm", "change")
		return git("rev-parse", "HEAD")
	}
	git("init", "-q", "-b", "main")
	write("keep", "1")
	write("dir/same", "same")
	write("dir/old", "old")
	first := commit()
	git("tag", "-a", "v1", "-m", "v1")
	tag := git("rev-parse", "v1")
	git("rm", "-q", "dir/old")
	write("keep", "2")
	write("added", "new")
	second := commit()

	// The first server hands out single commits, the second only branches.
	serve := func(allow string) string {
		git("config", "uploadpack.allowReachableSHA1InWant", allow)
		server := httptest.NewServer(&cgi.Handler{Path: gitPath, Args: []string{"http-backend"}, Env: []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1"}})
		t.Cleanup(server.Close)
		return server.URL + "/repo"
	}
	blob := func(content string) plumbing.Hash {
		return plumbing.ComputeHash(plumbing.BlobObject, []byte(content))
	}
	want := CheckoutFiles{
		Previous: map[string]plumbing.Hash{"keep": blob("1"), "dir/same": blob("same"), "dir/old": blob("old")},
		Next:     map[string]plumbing.Hash{"keep": blob("2"), "dir/same": blob("same"), "added": blob("new")},
		Removed:  map[string]plumbing.Hash{"dir/old": blob("old")},
	}
	for _, allow := range []string{"true", "false"} {
		t.Run("single commits "+allow, func(t *testing.T) {
			cfg := &gittypes.RepoConfig{URL: serve(allow)}
			for _, from := range []string{first, tag} {
				got, err := FilesBetween(t.Context(), cfg, from, second)
				require.NoError(t, err)
				require.Equal(t, want, got)
			}
			removed, err := RemovedFiles(t.Context(), cfg, first, second)
			require.NoError(t, err)
			require.Equal(t, want.Removed, removed)
			files, err := FilesBetween(t.Context(), cfg, strings.Repeat("1", 40), second)
			require.Error(t, err)
			require.Zero(t, files)
		})
	}

	t.Run("nothing to compare", func(t *testing.T) {
		cfg := &gittypes.RepoConfig{URL: "http://127.0.0.1:1/none"}
		for _, commits := range [][2]string{{"", second}, {second, second}, {"oldHash", second}} {
			files, err := FilesBetween(t.Context(), cfg, commits[0], commits[1])
			require.NoError(t, err)
			require.Zero(t, files)
			got, err := RemovedFiles(t.Context(), cfg, commits[0], commits[1])
			require.NoError(t, err)
			require.Empty(t, got)
		}
	})
}

func TestRemovedFilesAzureDevOps(t *testing.T) {
	_, err := RemovedFiles(t.Context(), &gittypes.RepoConfig{URL: "https://dev.azure.com/org/project/_git/repo"}, strings.Repeat("1", 40), strings.Repeat("2", 40))
	require.ErrorContains(t, err, "Azure DevOps")
}
