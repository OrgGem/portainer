package deployments

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/dataservices/source"
	dockerclient "github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/api/git"
	gittypes "github.com/portainer/portainer/api/git/types"
	"github.com/portainer/portainer/api/git/update"
	"github.com/portainer/portainer/api/gitops/runs"
	"github.com/portainer/portainer/api/gitops/workflows"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/stacks/stackutils"
	"github.com/portainer/portainer/pkg/libstack"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/rs/zerolog/log"
)

// Only the explicit, delegated path can proceed on a protected daemon. Empty
// mode keeps the pre-existing rules, including the default deny under Enforced.
func checkTriggerMode(db dataservices.DataStore, s *portainer.Stack) error {
	switch s.DeploymentMode {
	case runs.Automatic:
		if s.DeploymentIdentity == nil || s.GitApprovalRequired || s.GitReviewPolicy != nil {
			return security.ErrStackDockerAccessDenied
		}
		return nil
	case runs.Approval:
		if !s.GitApprovalRequired || s.DeploymentIdentity != nil {
			return security.ErrStackDockerAccessDenied
		}
	case "":
		if s.DeploymentIdentity != nil {
			return security.ErrStackDockerAccessDenied
		}
	default:
		return security.ErrStackDockerAccessDenied
	}
	if !s.GitApprovalRequired && (s.Type == portainer.DockerComposeStack || s.Type == portainer.DockerSwarmStack) {
		protected, err := security.EndpointHasUnattendedRestrictions(db, s.EndpointID)
		if err != nil || protected {
			return security.ErrStackDockerAccessDenied
		}
	}
	return nil
}

// StandaloneHost checks the connected daemon for both Local and Agent deployments.
func StandaloneHost(ctx context.Context, factory *dockerclient.ClientFactory, endpoint *portainer.Endpoint) (string, error) {
	if factory == nil {
		return "", errors.New("Docker client unavailable")
	}
	timeout := 10 * time.Second
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client, err := factory.CreateClient(endpoint, "", &timeout)
	if err != nil {
		return "", err
	}
	defer client.Close()
	info, err := client.Info(ctx)
	if err != nil || info.ID == "" || info.Swarm.LocalNodeState != "inactive" {
		return "", errors.New("cannot verify Docker Standalone host")
	}
	return info.ID, nil
}

type automaticTarget struct {
	user        *portainer.User
	endpoint    *portainer.Endpoint
	access      *stackutils.NetworkAccess
	userContext source.UserContext
	source      *portainer.Source
	cfg         *gittypes.RepoConfig
}

// Read the identity, its current permissions, and the exact Git connection in
// one database snapshot. Do not use the last editor or the webhook caller.
func readAutomaticTarget(tx dataservices.DataStoreTx, s *portainer.Stack, webhook bool) (*automaticTarget, error) {
	live, err := tx.Stack().Read(s.ID)
	if err != nil || s.DeploymentIdentity == nil || (live.Configuration != nil && live.Configuration.PendingRevision != "") ||
		live.DeploymentRevision != s.DeploymentRevision || live.DeploymentIdentity == nil ||
		*live.DeploymentIdentity != *s.DeploymentIdentity || live.ProjectPath != s.ProjectPath {
		return nil, errIdentityDenied
	}
	u, err := ResolveDeploymentIdentity(tx, live)
	if err != nil {
		return nil, err
	}
	ep, err := tx.Endpoint().Endpoint(live.EndpointID)
	if err != nil {
		return nil, err
	}
	teams, err := tx.TeamMembership().TeamMembershipsByUserID(u.ID)
	if err != nil {
		return nil, err
	}
	uc := source.NewUserContext(u, teams)
	src, file, err := workflows.GitSourceAndArtifactForStack(tx, uc, live.WorkflowID, live.ID)
	if err != nil || src == nil || file == nil || file.Path != live.EntryPoint ||
		(!webhook && src.Interval == "" && (live.AutoUpdate == nil || live.AutoUpdate.Interval == "")) ||
		(webhook && (live.AutoUpdate == nil || s.AutoUpdate == nil || live.AutoUpdate.Webhook == "" || live.AutoUpdate.Webhook != s.AutoUpdate.Webhook)) {
		return nil, errIdentityDenied
	}
	access, err := LoadNetworkAccessTx(tx, ep.ID, u)
	if err != nil || access.Unrestricted {
		return nil, errIdentityDenied
	}
	return &automaticTarget{user: u, endpoint: ep, access: access, userContext: uc, source: src, cfg: workflows.MergeSourceAndFile(src, file)}, nil
}

// Pulling an image can take minutes. Verify the delegation again before Up.
type beforeAutomaticUp struct{}

func runAutomatic(ctx context.Context, db dataservices.DataStore, s *portainer.Stack, deployer StackDeployer, gitService portainer.GitService, fs portainer.FileService, webhook bool, push GitPush, event *runs.Event) (string, string, error) {
	const revoked = "Deployment identity, source or trigger no longer authorized"
	var target *automaticTarget
	read := func(tx dataservices.DataStoreTx) error {
		next, err := readAutomaticTarget(tx, s, webhook)
		if err != nil || (target != nil && !target.source.Git.SameConnection(next.source.Git)) {
			return errIdentityDenied
		}
		target = next
		return nil
	}
	if err := db.ViewTx(read); err != nil {
		return "blocked", revoked, err
	}
	cfg := *target.cfg
	event.Ref, event.SourceID, event.Actor = cfg.ReferenceName, target.source.ID, target.user.Username
	if webhook && push.unrelated(event.Ref) {
		return "skipped", "Push to another branch", nil
	}
	if s.ProjectPath == "" || !filepath.IsLocal(s.EntryPoint) {
		return "blocked", "Invalid Compose project path", errIdentityDenied
	}
	// Keep the active checkout untouched throughout Git I/O, permission checks
	// and Compose validation. Even a forced redeploy uses a fresh checkout.
	temp, err := os.MkdirTemp(filepath.Dir(filepath.Clean(s.ProjectPath)), ".automatic-")
	if err != nil {
		return "failed", "Cannot stage Git checkout", err
	}
	defer os.RemoveAll(temp)
	dir := filepath.Join(temp, "checkout")
	deployed := cfg.ConfigHash
	if s.AutoUpdate != nil && s.AutoUpdate.ForceUpdate {
		cfg.ConfigHash = ""
	}
	cloneCtx, hash := git.WithCheckoutHash(ctx)
	changed, commit, fetchErr := update.UpdateGitObject(cloneCtx, gitService, fmt.Sprintf("stack:%d", s.ID), &cfg, false, dir)
	if *hash != "" {
		commit = *hash
	}
	event.Commit = commit
	if err := db.UpdateTx(func(tx dataservices.DataStoreTx) error {
		if err := read(tx); err != nil {
			return err
		}
		var failure error
		if fetchErr != nil {
			failure = errors.New("Git fetch failed")
		}
		return workflows.SaveStackStatus(tx, target.userContext, s.WorkflowID, s.ID, event.SourceID, failure)
	}); err != nil {
		return "blocked", revoked, err
	}
	if fetchErr != nil {
		return "fetch failed", "Git fetch failed", errors.New("Git fetch failed")
	}
	if !changed {
		return "skipped", "No Git changes", nil
	}
	if commit == "" || deployer == nil || fs == nil {
		return "blocked", "Cannot verify deployment inputs", errIdentityDenied
	}

	check := func(ctx context.Context) error {
		if err := db.ViewTx(read); err != nil {
			return err
		}
		host, err := StandaloneHost(ctx, deployer.GetDockerClientFactory(), target.endpoint)
		if err != nil || host != s.DeploymentIdentity.DaemonID {
			return errIdentityDenied
		}
		return nil
	}
	if err := check(ctx); err != nil {
		return "blocked", "Cannot verify deployment identity and Docker host", err
	}
	staged := *s
	staged.ProjectPath = dir
	if err := ValidateStackForUser(ctx, &staged, target.endpoint, target.user, target.access, deployer, fs); err != nil {
		return "blocked", "Compose validation failed for the deployment identity", errIdentityDenied
	}
	registries, err := getUserRegistries(db, target.user, s.EndpointID)
	if err != nil {
		return "blocked", "Cannot verify registry access", err
	}
	original := *s
	if err := db.UpdateTx(func(tx dataservices.DataStoreTx) error {
		if err := read(tx); err != nil {
			return err
		}
		stackutils.PrepareStackStatusForDeployment(s)
		return tx.Stack().Update(s.ID, s)
	}); err != nil {
		return "blocked", revoked, err
	}
	runs.Record(db, s, *event, "running", "Deploying Compose")
	ctx = event.DeploymentContext(ctx, s)
	ctx = context.WithValue(ctx, beforeAutomaticUp{}, func(ctx context.Context, options *portainer.ComposeOptions) error {
		if err := check(ctx); err != nil {
			return err
		}
		current, err := getUserRegistries(db, target.user, s.EndpointID)
		if err != nil {
			return errIdentityDenied
		}
		for _, registry := range options.Registries {
			if !slices.ContainsFunc(current, func(r portainer.Registry) bool { return r.ID == registry.ID }) {
				return errIdentityDenied
			}
		}
		options.Registries = current
		if err := ValidateStackForUser(ctx, s, target.endpoint, target.user, target.access, deployer, fs); err != nil {
			return errIdentityDenied
		}
		return nil
	})
	removed, note := RemovedSince(ctx, &cfg, deployed, commit)
	folder := &libstack.ReplacedFolder{Path: s.ProjectPath}
	ctx = libstack.WithReplacedFolder(ctx, folder)
	err = installAutomatic(folder, dir, removed, func() error {
		return deployer.DeployComposeStack(ctx, s, target.endpoint, registries, true, true, false)
	})
	if err != nil {
		reason := "Compose deployment failed. Check the running services."
		status := "failed"
		if errors.Is(err, ErrCheckoutRecovery) {
			reason = "Checkout recovery required. Inspect the previous directory before retrying."
			stackutils.UpdateStackStatusFromDeploymentResult(s, errors.New(reason))
		} else if errors.Is(err, ErrKeepFiles) {
			// Nothing was deployed.
			reason = "Cannot keep the local files of the stack folder. Nothing was deployed."
			stackutils.UpdateStackStatusFromDeploymentResult(s, errors.New(reason))
		} else if errors.Is(err, errIdentityDenied) {
			// Pull completed but Compose Up never started.
			reason, status = revoked, "blocked"
			*s = original
		} else {
			stackutils.UpdateStackStatusFromDeploymentResult(s, errors.New(reason))
		}
		return status, reason, errors.Join(err, db.Stack().Update(s.ID, s))
	}
	previous := *s
	stackutils.UpdateStackStatusFromDeploymentResult(s, nil)
	s.UpdateDate = time.Now().Unix()
	s.CurrentDeploymentInfo = &portainer.StackDeploymentInfo{RepositoryURL: cfg.URL, ReferenceName: cfg.ReferenceName, ConfigFilePath: cfg.ConfigFilePath, AdditionalFiles: s.AdditionalFiles, ConfigHash: commit, SourceID: event.SourceID}
	if err := db.UpdateTx(func(tx dataservices.DataStoreTx) error {
		// Docker already applied the checkout. Record its actual hash even if
		// permissions changed during Up, but never attach it to a new ref.
		wf, err := tx.Workflow().Read(s.WorkflowID)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(wf.Artifacts, func(a portainer.Artifact) bool {
			return a.StackID == s.ID && len(a.Files) == 1 && a.Files[0].SourceID == event.SourceID &&
				a.Files[0].Ref == cfg.ReferenceName && a.Files[0].Path == cfg.ConfigFilePath
		}) {
			return errors.New("workflow changed while deploying")
		}
		if err := workflows.UpdateArtifactFileForStack(tx, s.WorkflowID, s.ID, event.SourceID, func(a *portainer.ArtifactFile) { a.Hash = commit }); err != nil {
			return err
		}
		return tx.Stack().Update(s.ID, s)
	}); err != nil {
		const reason = "Services changed but persistence failed. Check the running services."
		stackutils.UpdateStackStatusFromDeploymentResult(&previous, errors.New(reason))
		return "failed", reason, errors.Join(err, db.Stack().Update(s.ID, &previous))
	}
	return "success", "Deployment completed" + note, nil
}

// RemovedSince lists what Git deleted between the deployed commit and the new
// one. When that cannot be read the deployment goes on and keeps every file, and
// the returned note says so.
func RemovedSince(ctx context.Context, cfg *gittypes.RepoConfig, deployed, commit string) (map[string]plumbing.Hash, string) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	removed, err := git.RemovedFiles(ctx, cfg, deployed, commit)
	if err != nil {
		log.Warn().Err(err).Msg("cannot list the files that Git removed, keeping them")
		return nil, ". Files removed from Git may remain in the stack folder."
	}
	return removed, ""
}

func installAutomatic(folder *libstack.ReplacedFolder, checkout string, removed map[string]plumbing.Hash, deploy func() error) error {
	project := folder.Path
	// Keep the backup outside the disposable staging directory so failed
	// recovery never deletes the previous checkout.
	backup := project + "-previous-" + filepath.Base(filepath.Dir(checkout))
	restore, err := InstallCheckout(project, checkout, backup, removed)
	if err != nil {
		return err
	}
	if err := deploy(); err != nil {
		restoreErr := restore()
		if restoreErr == nil {
			KeepMountedCheckout(folder, checkout)
		}
		return errors.Join(err, restoreErr)
	}
	_ = os.RemoveAll(backup)
	RemoveFailedCheckouts(project)
	return nil
}
