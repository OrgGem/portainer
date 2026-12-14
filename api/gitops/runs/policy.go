package runs

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"regexp"
	"slices"
	"strings"

	portainer "github.com/portainer/portainer/api"
)

var workflowRef = regexp.MustCompile(`^\.github/workflows/[a-zA-Z0-9_.-]+\.ya?ml@refs/heads/[A-Za-z0-9_./-]{1,180}$`)
var serviceName = regexp.MustCompile(`^[a-zA-Z0-9_.-]+$`)

// An incomplete trust policy must never silently fall back to unverified CI.
func ValidPolicy(p portainer.GitReviewPolicy) bool {
	if p.PromoteFrom < 0 {
		return false
	}
	if p.PublicKey == "" {
		return p.Repository == "" && p.Workflow == "" && p.PromoteFrom == 0
	}
	key, err := base64.StdEncoding.Strict().DecodeString(p.PublicKey)
	return err == nil && len(key) == ed25519.PublicKeySize && githubRepository.MatchString(p.Repository) && workflowRef.MatchString(p.Workflow)
}

// This canonical form is also produced by deploy/standalone/gitops/pin.py.
// Only the service/image map is shared across environments. Configuration
// changes are independently reviewed and bound to the exact checkout SHA.
func signedPayload(ci BuildInfo, workflow string, services []ServiceChange) []byte {
	lines := []string{"portainer-ci-v1", ci.Repository, workflow, ci.Commit, ci.Run, "success"}
	var images []string
	for _, svc := range services {
		if svc.Action == "removed" {
			continue
		}
		if svc.Build != nil || !serviceName.MatchString(svc.Name) || !validImageReference(svc.After) {
			return nil
		}
		images = append(images, svc.Name+"="+svc.After)
	}
	if len(images) == 0 {
		return nil
	}
	slices.Sort(images)
	return []byte(strings.Join(append(lines, images...), "\n") + "\n")
}

func (p *Preview) verifyBuild(policy portainer.GitReviewPolicy, raw any) {
	if slices.ContainsFunc(p.Services, func(s ServiceChange) bool { return s.Build != nil }) {
		p.Blocked = "Signed CI and staging promotion require prebuilt images. For Dockerfile builds use manual approval without requiring a signed CI result."
		return
	}
	fields, _ := raw.(map[string]any)
	workflow, _ := fields["workflow"].(string)
	signature, _ := fields["signature"].(string)
	if p.CI == nil || !ValidPolicy(policy) || policy.PublicKey == "" || p.CI.Repository != policy.Repository || workflow != policy.Workflow || fields["result"] != "success" {
		p.Blocked = "Expected a signed successful CI run from the configured repository and workflow."
		return
	}
	key, _ := base64.StdEncoding.Strict().DecodeString(policy.PublicKey)
	sig, err := base64.StdEncoding.Strict().DecodeString(signature)
	payload := signedPayload(*p.CI, workflow, p.Services)
	if err != nil || payload == nil || !ed25519.Verify(key, payload, sig) {
		p.Blocked = "Invalid CI signature. Check the build, service names and image references."
		return
	}
	p.CI.Verified = true
	p.CI.Workflow = workflow
	p.CI.Release = fmt.Sprintf("%x", sha256.Sum256(payload))
}

type Promotion struct {
	StackID portainer.StackID
	RunID   string
	Commit  string
}

func (p *Preview) CheckPromotion(source *portainer.Stack, j Journal) {
	run := j.LastSuccess
	if source.Status != portainer.StackStatusActive || source.CurrentDeploymentInfo == nil || run == nil ||
		j.LastAttempt == nil || j.LastAttempt.ID != run.ID || run.Commit != source.CurrentDeploymentInfo.ConfigHash ||
		run.CI == nil || !run.CI.Verified || run.CI.Release == "" {
		p.Blocked = "Staging must have a successful verified deployment with no later failed attempt."
		return
	}
	if p.CI == nil || !p.CI.Verified || run.CI.Release != p.CI.Release {
		p.Blocked = "The signed CI run and service images must match the latest staging deployment."
		return
	}
	p.Promotion = &Promotion{StackID: source.ID, RunID: run.ID, Commit: run.Commit}
}
