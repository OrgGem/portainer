package stacks

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
	"github.com/google/uuid"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/runtimeoptions"
	"github.com/portainer/portainer/api/stacks/logexport"
)

const changeLabel = "io.portainer.log-export.image-change"

func normalizeCollectorImage(ref string) string {
	return strings.TrimSpace(ref)
}

func resolveCollectorImage(ref string) string {
	if ref = normalizeCollectorImage(ref); ref != "" {
		return ref
	}
	return collectorImage
}

func validCollectorImage(ref string) bool {
	if ref == "" || len(ref) > 512 || strings.HasPrefix(ref, "-") || strings.Contains(ref, "://") {
		return false
	}
	for _, r := range ref {
		if r <= 0x20 || r >= 0x7f {
			return false
		}
	}
	return true
}

func imageVersion(ref string) string {
	switch normalizeCollectorImage(ref) {
	case "", collectorImage:
		return "0.63.0"
	case previousImage:
		return "0.62.0"
	}
	return ""
}

// A paused collector can still have enabled routes, so check both desired
// rules and the last applied graph before replacing the container image.
func maintenanceTarget(reg collectorRegistration, cfg logexport.Config, action, requestedImage string) string {
	if reg.ContainerID == "" || !reg.Paused || reg.SyncState != "Paused" || reg.PendingStop || reg.ImageChange != nil ||
		reg.LocalExportRoot != "" || reg.Migration != "" || reg.ReturnAt != 0 || len(reg.Readers) != 0 ||
		len(reg.StoppingRules) != 0 || len(reg.PendingRoutes) != 0 || len(reg.ActiveRoutes) != 0 || reg.AppliedRevision == 0 ||
		reg.AppliedRevision != reg.DesiredRevision || slices.ContainsFunc(cfg.Rules, func(r logexport.Rule) bool { return r.EnabledBy != 0 }) {
		return ""
	}
	current := resolveCollectorImage(reg.InstalledImage)
	if !validCollectorImage(current) {
		return ""
	}
	if requested := normalizeCollectorImage(requestedImage); requested != "" {
		if action == "upgrade" && validCollectorImage(requested) && requested != current {
			return requested
		}
		return ""
	}
	switch {
	case action == "configure":
		return current
	case action == "upgrade" && current == previousImage:
		return collectorImage
	case action == "downgrade" && current == collectorImage:
		return previousImage
	}
	return ""
}

func (h *Handler) replaceCollectorImage(ctx context.Context, d *client.Client, env portainer.EndpointID, s collectorStatus, action, requestedImage string, options *runtimeoptions.Options) collectorStatus {
	cfg, err := logexport.Read(h.DataStore, env)
	old := s.collectorRegistration
	ref := maintenanceTarget(old, cfg, action, requestedImage)
	idle, buildErr := logexport.CollectorConfig(nil)
	if err != nil || buildErr != nil || ref == "" || digestOf(idle) != old.Digest {
		s.Problem = "Stop all rules, sync an idle configuration and pause Vector before changing versions or settings"
		return s
	}
	if ensureImageWithAuth(ctx, d, h.DataStore, ref) != nil {
		s.Problem = "Cannot load the selected Vector image on this host"
		return s
	}
	if verifyCollectorRuntime(ctx, d, ref) != nil {
		s.Problem = "Selected image must include /bin/sh and the vector binary (for example, an alpine Vector image)"
		return s
	}
	change := &logexport.ImageChange{Token: uuid.NewString(), FromID: old.ContainerID, FromImage: old.InstalledImage, TargetImage: ref}
	old.ImageChange = change
	store := func(reg collectorRegistration) error {
		return h.DataStore.Connection().UpdateObject(logexport.Bucket, collectorKey(env), &reg)
	}
	if store(old) != nil {
		s.Problem = "Cannot record image maintenance"
		return s
	}
	// The durable registration is the commit point. A timeout from Docker or
	// the database may arrive after the corresponding side effect succeeded.
	finish := func() collectorStatus {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer cancel()
		reg, err := h.registration(env)
		if err != nil || reg.ImageChange == nil || reg.ImageChange.Token != change.Token || h.finishImageChange(cleanup, d, env, reg) != nil {
			s.Problem = "Image maintenance is pending recovery. Check the host and refresh"
			return s
		}
		reg.ImageChange = nil
		s.collectorRegistration = reg
		if reg.ContainerID == change.FromID {
			s.Problem = "Vector replacement not confirmed. The original collector is paused"
		}
		return s
	}
	if d.ContainerRename(ctx, old.ContainerID, backupName(change)) != nil {
		return finish()
	}
	next := s
	next.ImageChange = change
	next.InstalledImage = ref
	next.Runtime = options
	next.ContainerID, err = h.createCollectorImage(ctx, d, env, next.collectorRegistration)
	if err != nil {
		return finish()
	}
	// Never start the previous file. Stage a fresh idle revision with a new
	// operation ID and require its SHA, startup generation and ACK.
	next.SyncState = "Pending"
	next.DesiredRevision++
	next.OperationID = ""
	next.Request = nil
	target := &dockerApply{d: d, ep: env, reg: next.collectorRegistration}
	defer target.close()
	next = applyRevision(ctx, target, next, idle, nil, func(collectorRegistration) error { return nil })
	if next.Problem != "" || next.SyncState != "Synced" || next.AppliedRevision != next.DesiredRevision || target.halt(ctx) != nil {
		return finish()
	}
	next.SyncState = "Paused"
	if store(next.collectorRegistration) != nil {
		return finish()
	}
	return finish()
}

func backupName(change *logexport.ImageChange) string { return collectorName + "-old-" + change.Token }

type imageDocker interface {
	ContainerInspect(context.Context, string) (container.InspectResponse, error)
	ContainerRemove(context.Context, string, container.RemoveOptions) error
	ContainerRename(context.Context, string, string) error
	ContainerStop(context.Context, string, container.StopOptions) error
}

func (h *Handler) finishImageChange(ctx context.Context, d imageDocker, env portainer.EndpointID, reg collectorRegistration) error {
	if err := recoverImage(ctx, d, env, reg); err != nil {
		return err
	}
	reg.ImageChange = nil
	return h.DataStore.Connection().UpdateObject(logexport.Bucket, collectorKey(env), &reg)
}

// Before commit, remove only a candidate carrying our unique transaction
// label and restore the old name. After commit, only retire the old ID.
// Both paths tolerate a crash between any Docker call and the final DB write.
func recoverImage(ctx context.Context, d imageDocker, env portainer.EndpointID, reg collectorRegistration) error {
	ch := reg.ImageChange
	if ch == nil || uuid.Validate(ch.Token) != nil || !reg.Paused || ch.FromID == "" || !validCollectorImage(ch.TargetImage) || !validCollectorImage(resolveCollectorImage(ch.FromImage)) {
		return logexport.ErrConflict
	}
	previous := reg
	previous.ContainerID, previous.InstalledImage = ch.FromID, ch.FromImage
	old, err := d.ContainerInspect(ctx, ch.FromID)
	committed := reg.ContainerID != ch.FromID
	gone := errdefs.IsNotFound(err)
	if err != nil && (!gone || !committed) {
		return err
	}
	renamed := false
	if !gone {
		if old.ContainerJSONBase == nil {
			return logexport.ErrConflict
		}
		renamed = old.Name == "/"+backupName(ch)
		base := *old.ContainerJSONBase
		if renamed {
			base.Name = "/" + collectorName
		}
		old.ContainerJSONBase = &base
		if !ownsCollector(old, previous, env) || old.State.Running || old.State.Restarting {
			return logexport.ErrConflict
		}
	}
	if !committed && !renamed {
		return nil
	}
	v, err := d.ContainerInspect(ctx, collectorName)
	if err == nil {
		if v.ContainerJSONBase == nil {
			return logexport.ErrConflict
		}
		candidate := reg
		candidate.ContainerID, candidate.InstalledImage = v.ID, ch.TargetImage
		if !ownsCollector(v, candidate, env) || v.Config.Labels[changeLabel] != ch.Token {
			return logexport.ErrConflict
		}
		if committed {
			if v.ID != reg.ContainerID || reg.InstalledImage != ch.TargetImage || v.State.Running || v.State.Restarting {
				return logexport.ErrConflict
			}
			if gone {
				return nil
			}
			if !renamed {
				return logexport.ErrConflict
			}
			return d.ContainerRemove(ctx, ch.FromID, container.RemoveOptions{})
		}
		if v.State.Running || v.State.Restarting {
			seconds := 8
			if err := d.ContainerStop(ctx, v.ID, container.StopOptions{Timeout: &seconds}); err != nil {
				return err
			}
		}
		if err := d.ContainerRemove(ctx, v.ID, container.RemoveOptions{}); err != nil {
			return err
		}
	} else if committed || !errdefs.IsNotFound(err) {
		return err
	}
	return d.ContainerRename(ctx, ch.FromID, collectorName)
}
