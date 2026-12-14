package runs

import (
	"crypto/ed25519"
	"encoding/base64"
	"strings"
	"testing"

	portainer "github.com/portainer/portainer/api"
	"github.com/stretchr/testify/require"
)

func TestSignedRelease(t *testing.T) {
	public, secret, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	policy := portainer.GitReviewPolicy{PublicKey: base64.StdEncoding.EncodeToString(public), Repository: "example/app", Workflow: ".github/workflows/staging.yml@refs/heads/main"}
	require.True(t, ValidPolicy(policy))
	require.False(t, ValidPolicy(portainer.GitReviewPolicy{PromoteFrom: 1}))
	require.False(t, ValidPolicy(portainer.GitReviewPolicy{Repository: policy.Repository}))
	sha := strings.Repeat("a", 40)
	image := "example/app@sha256:" + strings.Repeat("1", 64)
	payload := "portainer-ci-v1\nexample/app\n" + policy.Workflow + "\n" + sha + "\n42\nsuccess\napi=" + image + "\nworker=" + image + "\n"
	sig := base64.StdEncoding.EncodeToString(ed25519.Sign(secret, []byte(payload)))
	for _, change := range []string{"valid", "repository", "workflow", "run", "commit", "signature", "result", "image", "service", "key"} {
		t.Run(change, func(t *testing.T) {
			fields := map[string]any{"repository": policy.Repository, "workflow": policy.Workflow, "run": "42", "commit": sha, "signature": sig, "result": "success", "Verified": true}
			config := policy
			services := []ServiceChange{{Name: "worker", After: image}, {Name: "removed", Action: "removed"}, {Name: "api", After: image}}
			switch change {
			case "valid":
			case "key":
				config.PublicKey = "xxx"
			case "image":
				services[0].After = image[:len(image)-1] + "2"
			case "service":
				services[0].Name = "job"
			case "repository":
				fields["repository"] = "other/repo"
			case "commit":
				fields["commit"] = strings.Repeat("c", 40)
			case "run":
				fields["run"] = "43"
			default:
				fields[change] = "other"
			}
			p := Preview{CI: buildInfo(fields), Services: services}
			p.verifyBuild(config, fields)
			if change == "valid" {
				require.True(t, p.CI.Verified)
				require.Len(t, p.CI.Release, 64)
				require.Empty(t, p.Blocked)
			} else {
				require.NotEmpty(t, p.Blocked)
				require.False(t, p.CI.Verified)
			}
		})
	}
}

func TestSignedTagsBindTheExactServiceReference(t *testing.T) {
	public, secret, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	policy := portainer.GitReviewPolicy{PublicKey: base64.StdEncoding.EncodeToString(public), Repository: "example/app", Workflow: ".github/workflows/staging.yml@refs/heads/main"}
	sha := strings.Repeat("a", 40)
	const image = "ghcr.io/example/app:ci-42"
	payload := "portainer-ci-v1\nexample/app\n" + policy.Workflow + "\n" + sha + "\n42\nsuccess\napp=" + image + "\n"
	fields := map[string]any{"repository": policy.Repository, "workflow": policy.Workflow, "run": "42", "commit": sha, "result": "success",
		"signature": base64.StdEncoding.EncodeToString(ed25519.Sign(secret, []byte(payload)))}
	for _, ref := range []string{image, "ghcr.io/example/app:ci-43", "ghcr.io/example/app"} {
		p := Preview{CI: buildInfo(fields), Services: []ServiceChange{{Name: "app", After: ref}}}
		p.verifyBuild(policy, fields)
		require.Equal(t, ref == image, p.CI.Verified, ref)
		require.Equal(t, ref == image, p.Blocked == "", ref)
	}
}

func TestPromotionRequiresLastVerifiedSuccess(t *testing.T) {
	s := &portainer.Stack{ID: 9, Status: portainer.StackStatusActive, CurrentDeploymentInfo: &portainer.StackDeploymentInfo{ConfigHash: "staging"}}
	run := &Event{ID: "1", Status: "success", Commit: "staging", CI: &BuildInfo{Verified: true, Release: "authenticated"}}
	j := Journal{LastSuccess: run, LastAttempt: run}
	p := Preview{CI: &BuildInfo{Verified: true, Release: "authenticated"}}
	p.CheckPromotion(s, j)
	require.Equal(t, &Promotion{StackID: 9, Commit: "staging", RunID: "1"}, p.Promotion)
	for _, change := range []string{"different build", "stopped", "failed", "not verified", "old state"} {
		t.Run(change, func(t *testing.T) {
			src, hist := *s, j
			next := Preview{CI: &BuildInfo{Verified: true, Release: "authenticated"}}
			switch change {
			case "different build":
				next.CI.Release = "different"
			case "stopped":
				src.Status = portainer.StackStatusInactive
			case "failed":
				hist.LastAttempt = &Event{ID: "2", Status: "failed"}
			case "not verified":
				next.CI.Verified = false
			case "old state":
				src.CurrentDeploymentInfo = nil
			}
			next.CheckPromotion(&src, hist)
			require.NotEmpty(t, next.Blocked)
			require.Nil(t, next.Promotion)
		})
	}
}

func TestStagingLockDoesNotWaitOnBusyStack(t *testing.T) {
	unlock := Lock(123)
	_, ok := TryLock(123)
	unlock()
	require.False(t, ok)
	release, ok := TryLock(123)
	require.True(t, ok)
	release()
}
