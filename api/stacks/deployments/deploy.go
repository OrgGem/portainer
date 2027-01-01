package deployments

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/agent"
	"github.com/portainer/portainer/api/crypto"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/dataservices/source"
	"github.com/portainer/portainer/api/filesystem"
	"github.com/portainer/portainer/api/git"
	gittypes "github.com/portainer/portainer/api/git/types"
	"github.com/portainer/portainer/api/git/update"
	"github.com/portainer/portainer/api/gitops/runs"
	"github.com/portainer/portainer/api/gitops/workflows"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/scheduler"
	"github.com/portainer/portainer/api/stacks/stackutils"

	"github.com/pkg/errors"
	"github.com/rs/zerolog/log"
	"golang.org/x/sync/singleflight"
)

type StackAuthorMissingErr struct {
	stackID    int
	authorName string
}

func (e *StackAuthorMissingErr) Error() string {
	return fmt.Sprintf("stack's %v author %s is missing", e.stackID, e.authorName)
}

var singleflightGroup = &singleflight.Group{}

// RedeployWhenChanged pull and redeploy the stack when git repo changed
// Stack will always be redeployed if force deployment is set to true
func RedeployWhenChanged(ctx context.Context, stackID portainer.StackID, deployer StackDeployer, datastore dataservices.DataStore, gitService portainer.GitService, fileService portainer.FileService) error {
	return redeployForTrigger(ctx, stackID, deployer, datastore, gitService, fileService, GitPush{}, false)
}

// RedeployWhenChangedFromWebhook pulls and redeploys the stack when git repo changed, including inactive stacks.
func RedeployWhenChangedFromWebhook(ctx context.Context, stackID portainer.StackID, deployer StackDeployer, datastore dataservices.DataStore, gitService portainer.GitService, fileService portainer.FileService) error {
	return redeployForTrigger(ctx, stackID, deployer, datastore, gitService, fileService, GitPush{}, true)
}

// RedeployFromWebhook rechecks the hook registration after resolving the stack.
func RedeployFromWebhook(ctx context.Context, stackID portainer.StackID, deployer StackDeployer, datastore dataservices.DataStore, gitService portainer.GitService, fileService portainer.FileService, push GitPush) error {
	if push.WebhookID == "" {
		return errors.New("missing stack webhook")
	}
	return redeployForTrigger(ctx, stackID, deployer, datastore, gitService, fileService, push, true)
}

func redeployForTrigger(ctx context.Context, stackID portainer.StackID, deployer StackDeployer, datastore dataservices.DataStore, gitService portainer.GitService, fileService portainer.FileService, push GitPush, isWebhook bool) error {
	stack, err := datastore.Stack().Read(stackID)
	if dataservices.IsErrObjectNotFound(err) {
		return scheduler.NewPermanentError(errors.WithMessagef(err, "failed to get the stack %v", stackID))
	} else if err != nil {
		return errors.WithMessagef(err, "failed to get the stack %v", stackID)
	}

	if push.WebhookID != "" && (stack.AutoUpdate == nil || !strings.EqualFold(stack.AutoUpdate.Webhook, push.WebhookID)) {
		return errors.New("stack webhook changed")
	}
	trigger := "schedule"
	if isWebhook {
		trigger = "webhook"
	}
	if !isWebhook && stack.Status == portainer.StackStatusInactive {
		log.Debug().Int("stack_id", int(stack.ID)).Msg("skipping the redeploy of an inactive stack")
		runs.Record(datastore, stack, runs.NewOperation(ctx, trigger, "system"), "skipped", "Stack is stopped")
		return nil
	}
	// A source schedule may be shared by many stacks. Decide per stack before
	// contacting Git, then check again inside the worker after taking the lock.
	if stack.DeploymentMode == runs.Manual {
		if isWebhook {
			runs.Record(datastore, stack, runs.NewOperation(ctx, trigger, "system"), "skipped", "Manual deployment mode")
		}
		return nil
	}
	if err := checkTriggerMode(datastore, stack); err != nil {
		runs.Record(datastore, stack, runs.NewOperation(ctx, trigger, "system"), "blocked", "Environment requires an authorized user")
		return err
	}

	// Webhook
	if isWebhook {
		return redeployWhenChanged(ctx, stack, deployer, datastore, gitService, fileService, true, push)
	}

	// Polling
	_, err, _ = singleflightGroup.Do(strconv.Itoa(int(stackID)), func() (any, error) {
		return nil, redeployWhenChanged(ctx, stack, deployer, datastore, gitService, fileService, false, push)
	})

	return err
}

func redeployWhenChanged(ctx context.Context, stack *portainer.Stack, deployer StackDeployer, datastore dataservices.DataStore, gitService portainer.GitService, fileService portainer.FileService, webhook bool, push GitPush) error {
	log.Debug().Int("stack_id", int(stack.ID)).Msg("redeploying stack")

	if stack.WorkflowID == 0 {
		return nil // do nothing if it isn't a git-based stack
	}

	endpoint, err := datastore.Endpoint().Endpoint(stack.EndpointID)
	if dataservices.IsErrObjectNotFound(err) {
		return scheduler.NewPermanentError(
			errors.WithMessagef(err,
				"failed to find the environment %v associated to the stack %v",
				stack.EndpointID,
				stack.ID,
			),
		)
	} else if err != nil {
		return errors.WithMessagef(err, "failed to find the environment %v associated to the stack %v", stack.EndpointID, stack.ID)
	}

	author := cmp.Or(stack.UpdatedBy, stack.CreatedBy)

	var user *portainer.User
	if stack.DeploymentMode == runs.Automatic {
		user, err = ResolveDeploymentIdentity(datastore, stack)
		if err != nil {
			runs.Record(datastore, stack, runs.NewOperation(ctx, triggerName(webhook), "system"), "blocked", "Deployment identity or scope no longer valid")
			return security.ErrStackDockerAccessDenied
		}
	} else {
		user, err = datastore.User().UserByUsername(author)
	}
	if err != nil {
		log.Warn().
			Int("stack_id", int(stack.ID)).
			Str("stack", stack.Name).
			Str("author", author).
			Int("endpoint_id", int(stack.EndpointID)).
			Msg("cannot auto update a stack, stack author user is missing")

		runs.Record(datastore, stack, runs.NewOperation(ctx, triggerName(webhook), "system"), "blocked", "Stack author unavailable")
		return &StackAuthorMissingErr{int(stack.ID), author}
	}

	if !isEnvironmentOnline(endpoint) {
		runs.Record(datastore, stack, runs.NewOperation(ctx, triggerName(webhook), "system"), "skipped", "Environment offline")
		return nil
	}

	if webhook {
		if push.Ref != "" {
			userContext, err := deploymentUserContext(datastore, user)
			if err != nil {
				return err
			}
			src, file, err := workflows.GitSourceAndArtifactForStack(datastore, userContext, stack.WorkflowID, stack.ID)
			if err != nil {
				return err
			}
			if src != nil && file != nil && push.unrelated(file.Ref) {
				event := runs.NewOperation(ctx, "webhook", "system")
				event.Ref, event.SourceID = file.Ref, src.ID
				runs.Record(datastore, stack, event, "skipped", "Push to another branch")
				return nil
			}
		}
		webhooks.submit(stack.ID, webhookJob{delivery: push.DeliveryID, run: func() {
			if err := redeployWhenChangedSecondStage(ctx, stack, deployer, datastore, gitService, fileService, user, endpoint, true, push); err != nil {
				log.Error().Err(err).Int("stack_id", int(stack.ID)).Msg("webhook failed to redeploy a stack")
			}
		}})
		return nil
	}
	return redeployWhenChangedSecondStage(ctx, stack, deployer, datastore, gitService, fileService, user, endpoint, false, push)
}

func deploymentUserContext(datastore dataservices.DataStore, user *portainer.User) (source.UserContext, error) {
	var teams []portainer.TeamMembership
	err := datastore.ViewTx(func(tx dataservices.DataStoreTx) error {
		var err error
		teams, err = tx.TeamMembership().TeamMembershipsByUserID(user.ID)
		return err
	})
	return source.NewUserContext(user, teams), err
}

func triggerName(webhook bool) string {
	if webhook {
		return "webhook"
	}
	return "schedule"
}

func redeployWhenChangedSecondStage(
	ctx context.Context,
	stack *portainer.Stack,
	deployer StackDeployer,
	datastore dataservices.DataStore,
	gitService portainer.GitService,
	fileService portainer.FileService,
	user *portainer.User,
	endpoint *portainer.Endpoint,
	webhook bool,
	push GitPush,
) (result error) {
	unlock := runs.Lock(stack.ID)
	defer unlock()
	live, err := datastore.Stack().Read(stack.ID)
	if err != nil {
		return err
	}
	e := runs.NewOperation(ctx, triggerName(webhook), "system")
	status, reason := "skipped", "No Git changes"
	if user != nil {
		e.ExecutingUser(user)
	}
	defer func() {
		if result != nil && status != "blocked" {
			if reason == "Git fetch failed" || reason == "Git source unavailable" {
				status = "fetch failed"
			} else {
				status = "failed"
			}
		}
		runs.Record(datastore, stack, e, status, reason)
	}()
	// A queued refresh can follow a successful deployment with a newer
	// UpdateDate. Only use the live configuration under the same registration,
	// workflow, author and approval mode. Resolve the source again below.
	if live.DeploymentMode != stack.DeploymentMode || live.DeploymentRevision != stack.DeploymentRevision {
		reason = "Deployment settings changed"
		return nil
	}
	if webhook && (live.AutoUpdate == nil || (stack.AutoUpdate != nil && live.AutoUpdate.Webhook != stack.AutoUpdate.Webhook) ||
		live.GitApprovalRequired != stack.GitApprovalRequired || (live.DeploymentMode != runs.Automatic && cmp.Or(live.UpdatedBy, live.CreatedBy) != user.Username)) {
		reason = "Stack webhook or approval settings changed"
		return nil
	}
	if live.EndpointID != stack.EndpointID || live.WorkflowID != stack.WorkflowID || (!webhook && (live.UpdateDate != stack.UpdateDate || live.Status == portainer.StackStatusInactive)) || live.Status == portainer.StackStatusDeploying {
		reason = "Stack changed or is busy"
		return nil
	}
	stack = live
	if err := checkTriggerMode(datastore, stack); err != nil {
		status, reason = "blocked", "Environment restricts automatic deployment"
		return err
	}
	if stack.DeploymentMode == runs.Automatic {
		e.Actor = user.Username
		status, reason, err = runAutomatic(ctx, datastore, stack, deployer, gitService, fileService, webhook, push, &e)
		return err
	}
	reason = "Git source unavailable"
	var (
		teamMemberships []portainer.TeamMembership
		networkAccess   *stackutils.NetworkAccess
	)
	if err := datastore.ViewTx(func(tx dataservices.DataStoreTx) error {
		var err error
		teamMemberships, err = tx.TeamMembership().TeamMembershipsByUserID(user.ID)
		if err != nil {
			return err
		}

		if stack.Type == portainer.KubernetesStack {
			return nil
		}

		networkAccess, err = LoadNetworkAccessTx(tx, endpoint.ID, user)

		return err
	}); err != nil {
		return err
	}
	userContext := source.NewUserContext(user, teamMemberships)
	gitSrc, file, err := workflows.GitSourceAndArtifactForStack(datastore, userContext, stack.WorkflowID, stack.ID)
	if err != nil {
		return errors.WithMessagef(err, "failed to load git config for stack %v", stack.ID)
	}

	if gitSrc == nil {
		return nil
	}

	gitConfig := workflows.MergeSourceAndFile(gitSrc, file)

	e.Ref, e.SourceID = gitConfig.ReferenceName, gitSrc.ID
	if webhook && push.unrelated(e.Ref) {
		reason = "Push to another branch"
		return nil
	}
	reason = "Git fetch failed"
	if stack.GitApprovalRequired {
		username, password, err := gittypes.ResolveCredentials(gitConfig.Authentication, gitConfig.URL, gitConfig.TLSSkipVerify)
		if err != nil {
			return err
		}
		checkCtx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		hash, err := gitService.LatestCommitID(checkCtx, gitConfig.URL, gitConfig.ReferenceName, username, password, gitConfig.TLSSkipVerify)
		if err != nil {
			return err
		}
		e.Commit = hash
		status, reason = "detected", "Review required"
		if stack.Status == portainer.StackStatusActive && ((stack.CurrentDeploymentInfo != nil && stack.CurrentDeploymentInfo.ConfigHash == hash) || (stack.CurrentDeploymentInfo == nil && gitConfig.ConfigHash == hash)) {
			status, reason = "skipped", "Already deployed"
		} else if len(stack.GitWatchPaths) > 0 {
			// Inspect a disposable checkout. Leave any active approval intact.
			tmp, err := os.MkdirTemp("", "portainer-detect-")
			if err != nil {
				return err
			}
			defer func() { _ = os.RemoveAll(tmp) }()
			dir := filesystem.JoinPaths(tmp, "checkout")
			e.Commit, err = git.CheckoutForReview(checkCtx, dir, gitConfig)
			if err != nil {
				return err
			}
			preview, err := runs.Compare(stack, dir, e.Commit)
			if err != nil {
				status, reason = "blocked", "Unable to compare repository. Check changes manually."
				return err
			}
			e.CI = preview.CI
			status, reason = preview.Outcome(stack)
		}
		return nil
	}
	var gitCommitChangedOrForceUpdate bool

	if !stack.FromAppTemplate {
		cloneCtx, hash := git.WithCheckoutHash(ctx)
		updated, newHash, err := update.UpdateGitObject(cloneCtx, gitService, fmt.Sprintf("stack:%d", stack.ID), gitConfig, false, stack.ProjectPath)
		if err != nil {
			if txErr := datastore.UpdateTx(func(tx dataservices.DataStoreTx) error {
				return workflows.SaveStackStatus(tx, userContext, stack.WorkflowID, stack.ID, gitSrc.ID, err)
			}); txErr != nil {
				return fmt.Errorf("git check failed for stack %d: %w (and failed to persist status: %w)", stack.ID, err, txErr)
			}

			return err
		}

		if txErr := datastore.UpdateTx(func(tx dataservices.DataStoreTx) error {
			return workflows.SaveStackStatus(tx, userContext, stack.WorkflowID, stack.ID, gitSrc.ID, nil)
		}); txErr != nil {
			return fmt.Errorf("failed to persist git sync status for stack %d: %w", stack.ID, txErr)
		}

		if updated {
			if *hash != "" {
				newHash = *hash
			}
			// The clone wrote over the folder, so what Git deleted is still there.
			files, _ := FilesSince(ctx, gitConfig, gitConfig.ConfigHash, newHash)
			if err := RemoveDeletedFiles(stack.ProjectPath, files.Removed); err != nil {
				log.Warn().Err(err).Int("stack_id", int(stack.ID)).Msg("cannot remove files that Git deleted")
			}
			gitConfig.ConfigHash = newHash

			stack.UpdateDate = time.Now().Unix()
			gitCommitChangedOrForceUpdate = updated
		}
		e.Commit = newHash

		if stack.AutoUpdate != nil && stack.AutoUpdate.ForceUpdate {
			gitCommitChangedOrForceUpdate = true
		}
	}

	if !gitCommitChangedOrForceUpdate {
		reason = "No Git changes"
		return nil
	}
	reason = "Deployment preparation failed"
	runs.Record(datastore, stack, e, "running", "Deploying Compose")
	ctx = e.DeploymentContext(ctx, stack)

	if err := datastore.UpdateTx(func(tx dataservices.DataStoreTx) error {
		stackutils.PrepareStackStatusForDeployment(stack)
		return tx.Stack().Update(stack.ID, stack)
	}); err != nil {
		return errors.WithMessagef(err, "failed to set the deploying status for stack %v", stack.ID)
	}

	previousDeploymentInfo := stack.CurrentDeploymentInfo

	stack.CurrentDeploymentInfo = &portainer.StackDeploymentInfo{
		RepositoryURL:   gitConfig.URL,
		ReferenceName:   gitConfig.ReferenceName,
		ConfigFilePath:  gitConfig.ConfigFilePath,
		AdditionalFiles: stack.AdditionalFiles,
		ConfigHash:      gitConfig.ConfigHash,
		SourceID:        gitSrc.ID,
	}

	registries, err := getUserRegistries(datastore, user, endpoint.ID)
	if dataservices.IsErrObjectNotFound(err) {
		return scheduler.NewPermanentError(err)
	} else if err != nil {
		return err
	}

	redeployStack := func(stack *portainer.Stack) error {
		var err error

		if err := ValidateStackForUser(ctx, stack, endpoint, user, networkAccess, deployer, fileService); err != nil {
			return err
		}
		switch stack.Type {
		case portainer.DockerComposeStack:
			if stackutils.IsRelativePathStack(stack) {
				err = deployer.DeployRemoteComposeStack(ctx, user.ID, stack, endpoint, registries, true, true, false)
			} else {
				err = deployer.DeployComposeStack(ctx, stack, endpoint, registries, true, true, false)
			}

			if err != nil {
				return errors.WithMessagef(err, "failed to deploy a docker compose stack %v", stack.ID)
			}
		case portainer.DockerSwarmStack:
			if stackutils.IsRelativePathStack(stack) {
				err = deployer.DeployRemoteSwarmStack(ctx, user.ID, stack, endpoint, registries, true, true)
			} else {
				err = deployer.DeploySwarmStack(ctx, stack, endpoint, registries, true, true)
			}
			if err != nil {
				return errors.WithMessagef(err, "failed to deploy a docker compose stack %v", stack.ID)
			}
		case portainer.KubernetesStack:
			log.Debug().Int("stack_id", int(stack.ID)).Msg("deploying a kube app")

			if err := deployer.DeployKubernetesStack(ctx, stack, endpoint, user); err != nil {
				return errors.WithMessagef(err, "failed to deploy a kubernetes app stack %v", stack.ID)
			}
		default:
			return errors.Errorf("cannot update stack, type %v is unsupported", stack.Type)
		}

		return nil
	}

	reason = "Deployment failed"
	deployErr := redeployStack(stack)
	if deployErr != nil {
		stack.CurrentDeploymentInfo = previousDeploymentInfo
	}

	if err := datastore.UpdateTx(func(tx dataservices.DataStoreTx) error {
		stack.UpdateDate = time.Now().Unix()

		stackutils.UpdateStackStatusFromDeploymentResult(stack, deployErr)
		if err := tx.Stack().Update(stack.ID, stack); err != nil {
			return err
		}

		if deployErr != nil {
			return nil
		}

		newHash := gitConfig.ConfigHash

		return workflows.UpdateArtifactFileForStack(tx, stack.WorkflowID, stack.ID, gitSrc.ID, func(a *portainer.ArtifactFile) {
			a.Hash = newHash
			a.RefStatus = portainer.SourceStatusHealthy
			a.RefError = ""
			a.PathStatus = portainer.SourceStatusHealthy
			a.PathError = ""
		})
	}); err != nil {
		return errors.WithMessagef(err, "failed to update the stack %v", stack.ID)
	}

	if deployErr != nil {
		status = "failed"
	} else {
		status, reason = "success", "Deployment completed"
	}
	return nil
}

type erroredSwarmStack struct {
	stack    portainer.Stack
	endpoint *portainer.Endpoint
}

// ReconcileSwarmStackStatus flips errored Swarm stacks back to active once their live services recover.
func ReconcileSwarmStackStatus(ctx context.Context, datastore dataservices.DataStore, swarmStackManager portainer.SwarmStackManager) error {
	var erroredStacks []erroredSwarmStack

	if err := datastore.ViewTx(func(tx dataservices.DataStoreTx) error {
		stacks, err := tx.Stack().ReadAll(func(stack portainer.Stack) bool {
			return stack.Type == portainer.DockerSwarmStack && stack.Status == portainer.StackStatusError
		})
		if err != nil {
			return err
		}

		for _, stack := range stacks {
			endpoint, err := tx.Endpoint().Endpoint(stack.EndpointID)
			if err != nil {
				log.Warn().Err(err).Int("stack_id", int(stack.ID)).Msg("Failed to find the environment for stack status check")
				continue
			}

			erroredStacks = append(erroredStacks, erroredSwarmStack{stack: stack, endpoint: endpoint})
		}

		return nil
	}); err != nil {
		return errors.WithMessage(err, "failed to list errored swarm stacks")
	}

	for _, es := range erroredStacks {
		running, err := swarmStackManager.CheckRunningStatus(ctx, &es.stack, es.endpoint)
		if err != nil {
			log.Warn().Err(err).Int("stack_id", int(es.stack.ID)).Msg("Failed to check swarm stack status")
			continue
		}

		if !running {
			continue
		}

		if err := datastore.UpdateTx(func(tx dataservices.DataStoreTx) error {
			current, err := tx.Stack().Read(es.stack.ID)
			if err != nil {
				return err
			}

			if current.Status != portainer.StackStatusError {
				return nil
			}

			stackutils.UpdateStackStatusFromDeploymentResult(current, nil)

			return tx.Stack().Update(current.ID, current)
		}); err != nil {
			log.Error().Err(err).Int("stack_id", int(es.stack.ID)).Msg("Failed to update stack status after recovery")
		}
	}

	return nil
}

func getUserRegistries(datastore dataservices.DataStore, user *portainer.User, endpointID portainer.EndpointID) ([]portainer.Registry, error) {
	registries, err := datastore.Registry().ReadAll()
	if err != nil {
		return nil, errors.WithMessage(err, "unable to retrieve registries from the database")
	}

	if user.Role == portainer.AdministratorRole {
		return registries, nil
	}

	userMemberships, err := datastore.TeamMembership().TeamMembershipsByUserID(user.ID)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to fetch memberships of the stack author [%s]", user.Username)
	}

	filteredRegistries := make([]portainer.Registry, 0, len(registries))
	for _, registry := range registries {
		if security.AuthorizedRegistryAccess(&registry, user, userMemberships, endpointID) {
			filteredRegistries = append(filteredRegistries, registry)
		}
	}

	return filteredRegistries, nil
}

func isEnvironmentOnline(endpoint *portainer.Endpoint) bool {
	if endpoint.Type != portainer.AgentOnDockerEnvironment &&
		endpoint.Type != portainer.AgentOnKubernetesEnvironment {
		return true
	}

	tlsConfig, err := crypto.CreateTLSConfigurationFromDisk(endpoint.TLSConfig)
	if err != nil {
		return false
	}

	_, _, err = agent.GetAgentVersionAndPlatform(endpoint.URL, tlsConfig)
	return err == nil
}
