package runs

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/filesystem"
	gittypes "github.com/portainer/portainer/api/git/types"
	"github.com/stretchr/testify/require"
)

func TestPreviewScopeAndRedaction(t *testing.T) {
	old, next := t.TempDir(), t.TempDir()
	write := func(root, name, data string) {
		f := filesystem.JoinPaths(root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(f), 0700))
		require.NoError(t, os.WriteFile(f, []byte(data), 0600))
	}
	s := &portainer.Stack{ProjectPath: old, EntryPoint: "apps/one/compose.yml", GitWatchPaths: []string{"apps/one"}}
	compose := "services:\n  worker:\n    image: example@sha256:" + strings.Repeat("a", 64) + "\n    environment:\n      KEY: private-value\n"
	write(old, s.EntryPoint, compose)
	write(next, s.EntryPoint, compose)
	write(next, "apps/one-more/README", "unrelated")
	p, err := Compare(s, next, "new")
	require.NoError(t, err)
	require.Zero(t, p.Total)
	require.Empty(t, p.Blocked)
	write(old, "apps/one/deleted", "sensitive")
	write(next, "apps/one/renamed", "sensitive")
	write(next, s.EntryPoint, strings.ReplaceAll(compose, "private-value", "candidate-value"))
	p, err = Compare(s, next, "new")
	require.NoError(t, err)
	require.Equal(t, 3, p.Total)
	require.Equal(t, "changed", p.Services[0].Action)
	raw, err := json.Marshal(p)
	require.NoError(t, err)
	for _, secret := range []string{"private-value", "candidate-value", "sensitive"} {
		require.NotContains(t, string(raw), secret)
	}
	write(next, s.EntryPoint, compose+"    env_file: ../../shared.env\n")
	write(next, "shared.env", "not-visible")
	p, err = Compare(s, next, "new")
	require.NoError(t, err)
	require.Contains(t, p.Files, Change{"shared.env", "added"})
	require.NotEmpty(t, p.Warnings)
	write(next, s.EntryPoint, "services:\n  worker:\n    image: example:latest\n")
	p, err = Compare(s, next, "new")
	require.NoError(t, err)
	require.Empty(t, p.Blocked)
	require.Equal(t, "example:latest", p.Services[0].After)
	require.Contains(t, strings.Join(p.Warnings, " "), "mutable")
	require.NoError(t, os.Symlink(old, filesystem.JoinPaths(next, "escape")))
	_, err = Compare(s, next, "new")
	require.Error(t, err)
}

func TestReviewImageReferences(t *testing.T) {
	for _, tc := range []struct {
		image   string
		allowed bool
	}{
		{"alpine", true},
		{"nginx:latest", true},
		{"registry.example:5000/team/api:release-42", true},
		{"example/app@sha256:" + strings.Repeat("a", 64), true},
		{"example/app:v1@sha256:" + strings.Repeat("a", 64), true},
		{"", false},
		{"bad image", false},
		{"$IMAGE", false},
		{"example/app@sha256:1234", false},
	} {
		t.Run(tc.image, func(t *testing.T) {
			var p Preview
			p.inspect(composeFile{}, composeFile{Services: map[string]map[string]any{"app": {"image": tc.image}}}, t.TempDir(), "compose.yaml")
			require.Equal(t, tc.allowed, p.Blocked == "", p.Blocked)
			if tc.allowed {
				require.Equal(t, tc.image, p.Services[0].After)
				require.Equal(t, !strings.Contains(tc.image, "@"), len(p.Warnings) > 0)
			}
		})
	}
	for _, field := range []string{"extends", "profiles", "provider", "deploy", "scale"} {
		var p Preview
		p.inspect(composeFile{}, composeFile{Services: map[string]map[string]any{"app": {"image": "app:dev", field: "value"}}}, t.TempDir(), "compose.yaml")
		require.NotEmpty(t, p.Blocked, field)
	}
}

func TestReviewFingerprint(t *testing.T) {
	s := &portainer.Stack{ID: 1}
	cfg := &gittypes.RepoConfig{ReferenceName: "main"}
	first, err := Fingerprint(s, cfg, 1)
	require.NoError(t, err)
	cfg.ReferenceName = "other"
	second, err := Fingerprint(s, cfg, 1)
	require.NoError(t, err)
	require.NotEqual(t, first, second)
	s.Env = []portainer.Pair{{Name: "A", Value: "new"}}
	third, err := Fingerprint(s, cfg, 1)
	require.NoError(t, err)
	require.NotEqual(t, second, third)
	require.False(t, ValidPaths([]string{"../shared"}))
	require.False(t, ValidPaths([]string{"/tmp"}))
	require.True(t, ValidPaths([]string{"apps/api", "shared"}))
}

func TestJournalUpdatesAndRetention(t *testing.T) {
	var j Journal
	e := New("approve", "admin")
	e.Commit = "previous"
	j.Put(e)
	e.Status = "success"
	j.Put(e)
	require.Len(t, j.Events, 1)
	for range 110 {
		event := New("retry", "admin")
		event.Commit = "candidate"
		event.Status = "failed"
		j.Put(event)
	}
	require.Len(t, j.Events, 100)
	require.Equal(t, "previous", j.LastSuccess.Commit)
	require.Equal(t, "candidate", j.LastAttempt.Commit)
	require.Equal(t, "failed", j.LastAttempt.Status)
}

func TestCIClaim(t *testing.T) {
	dir := t.TempDir()
	commit := strings.Repeat("a", 40)
	content := "x-portainer-ci:\n  repository: example/app\n  commit: '" + commit + "'\n  run: '456'\nservices:\n  worker:\n    image: alpine@sha256:" + strings.Repeat("c", 64) + "\n"
	require.NoError(t, os.WriteFile(filesystem.JoinPaths(dir, "compose.yaml"), []byte(content), 0600))
	c, err := parseFile(dir, "compose.yaml")
	require.NoError(t, err)
	p := Preview{Commit: "config"}
	p.inspect(c, c, dir, "compose.yaml")
	require.Equal(t, &BuildInfo{Repository: "example/app", Commit: commit, Run: "456"}, p.CI)
	require.Equal(t, "config", p.Commit)
	bad := map[string]any{"repository": "https://example.org", "commit": commit, "run": "123"}
	require.Nil(t, buildInfo(bad))
	bad["repository"] = "example/app"
	bad["run"] = "123?token=private"
	require.Nil(t, buildInfo(bad))
}

func TestCompareIgnoresGeneratedStackEnvAndCleansEntryPoint(t *testing.T) {
	beforeDir := t.TempDir()
	afterDir := t.TempDir()
	compose := "services:\n  app:\n    image: alpine@sha256:" + strings.Repeat("a", 64) + "\n"
	require.NoError(t, os.WriteFile(filesystem.JoinPaths(beforeDir, "compose.yaml"), []byte(compose), 0600))
	require.NoError(t, os.WriteFile(filesystem.JoinPaths(beforeDir, "stack.env"), []byte("FOO=bar\n"), 0600))
	require.NoError(t, os.WriteFile(filesystem.JoinPaths(afterDir, "compose.yaml"), []byte(compose), 0600))

	s := &portainer.Stack{
		ProjectPath: beforeDir,
		EntryPoint:  "./compose.yaml",
		Env:         []portainer.Pair{{Name: "FOO", Value: "bar"}},
	}
	p, err := Compare(s, afterDir, "sha1")
	require.NoError(t, err)
	require.Empty(t, p.Files)
	require.Equal(t, 0, p.Total)
	status, _ := p.Outcome(s)
	require.Equal(t, "skipped", status)

	// Changing ./compose.yaml must still match even when GitWatchPaths covers another folder.
	updated := "services:\n  app:\n    image: alpine@sha256:" + strings.Repeat("b", 64) + "\n"
	require.NoError(t, os.WriteFile(filesystem.JoinPaths(afterDir, "compose.yaml"), []byte(updated), 0600))
	s.GitWatchPaths = []string{"other"}
	p, err = Compare(s, afterDir, "sha2")
	require.NoError(t, err)
	require.Equal(t, 1, p.Total)
	require.Equal(t, "compose.yaml", p.Files[0].Path)
}

func TestJournalCoalescesRepeatedSkippedPolls(t *testing.T) {
	var j Journal
	deploy := New("approve", "admin")
	deploy.Commit = "abc"
	deploy.Status = "success"
	j.Put(deploy)

	for range 150 {
		poll := New("schedule", "system")
		poll.Commit = "abc"
		poll.Status = "skipped"
		poll.Reason = "Already deployed"
		j.Put(poll)
	}
	require.Len(t, j.Events, 2)
	require.Equal(t, "skipped", j.Events[0].Status)
	require.Equal(t, "success", j.Events[1].Status)
	require.Equal(t, "success", j.LastDetected.Status)
}
