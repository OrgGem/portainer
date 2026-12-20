package traffic

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
	portainer "github.com/portainer/portainer/api"
)

var gatewayContainerID = regexp.MustCompile("^[0-9a-f]{64}$")

// Audit events use whole seconds. Skip the second containing the switch
// because the old and new revisions can share a backend name.
func confirmedFrom(s State) int64 {
	if s.Applied.ConfirmedAt > 0 && s.Applied.ConfirmedAt >= s.Applied.Created {
		return s.Applied.ConfirmedAt + 1
	}
	for _, event := range s.Audit {
		if event.Action == "confirm" && event.Result == "Synced" &&
			event.Revision == s.Applied.Number && event.Operation == s.Applied.Marker && event.At >= s.Applied.Created {
			return event.At + 1
		}
	}
	return 0
}

// ReadObserved is a bounded read of the managed HAProxy stdout stream. It
// never calls Execute, starts a helper or changes the gateway configuration.
// Open Docker lazily so an uninstalled or disabled gateway needs no I/O.
func ReadObserved(ctx context.Context, db portainer.Connection, id portainer.EndpointID, window int, connect func() (*client.Client, error)) Observed {
	now := time.Now().Unix()
	out := Observed{EndpointID: id, Window: window, From: now - int64(window), SampledAt: now,
		Status: "unavailable", Routes: []ObservedRoute{}}
	s, err := load(db, id)
	if err != nil {
		return out
	}
	if s.Pair.Token == "" {
		out.Status = "not_installed"
		return out
	}
	p, rev := s.Pair, s.Applied
	out.Status = "not_synced"
	if !gatewayContainerID.MatchString(p.Proxy) {
		return out
	}
	out.ContainerID, out.Revision = p.Proxy, rev.Number
	if s.Status != "Synced" || s.Pending != nil || s.Retiring != nil || s.HostID == "" ||
		p.ProxyID == "" || rev.Number < 1 || rev.Created <= 0 || rev.Marker == "" {
		return out
	}
	out.Routes = newObserved(rev).Routes
	if !slices.ContainsFunc(out.Routes, func(r ObservedRoute) bool { return r.Enabled }) {
		out.Status = "disabled"
		return out
	}

	d, err := connect()
	if err != nil {
		out.Status = "unavailable"
		return out
	}
	defer d.Close()
	info, err := d.Info(ctx)
	if err != nil {
		out.Status = "unavailable"
		return out
	}
	if info.ID != s.HostID || info.OSType != "linux" || info.Swarm.LocalNodeState != "inactive" {
		return out
	}
	c, err := d.ContainerInspect(ctx, p.Proxy)
	if err != nil {
		out.Status = "unavailable"
		return out
	}
	if c.ContainerJSONBase == nil || c.Config == nil || c.State == nil || c.ID != p.Proxy ||
		c.Image != p.ProxyID || c.Config.Labels[owner] != p.Token ||
		c.Config.Tty || !c.State.Running || c.State.Paused || c.State.Restarting {
		return out
	}
	started, err := time.Parse(time.RFC3339Nano, c.State.StartedAt)
	if err != nil || started.IsZero() {
		return out
	}
	confirmed := confirmedFrom(s)
	// An image replacement can boot a fresh gateway using an already
	// confirmed configuration, without adding a new confirmation event.
	// If the revision is newer than the process we need a matching event.
	if confirmed == 0 && started.Unix() <= rev.Created {
		return out
	}
	out.Status = "unavailable"
	out.From = min(now, max(out.From, started.Unix()+1, confirmed))
	if out.From == now {
		return out
	}
	logs, err := d.ContainerLogs(ctx, c.ID, container.LogsOptions{
		ShowStdout: true, Timestamps: true, Tail: strconv.Itoa(observedLimit + 1),
		Since: strconv.FormatInt(out.From, 10), Until: strconv.FormatInt(now, 10),
	})
	if err != nil {
		return out
	}
	defer logs.Close()
	if err := aggregateObserved(&out, rev, logs); err != nil || ctx.Err() != nil {
		// Do not return a misleading prefix after a broken stream.
		out.Routes = newObserved(rev).Routes
		out.Skipped, out.Truncated = 0, false
		return out
	}
	// A deploy or teardown can finish while Docker streams the sample.
	// Never publish its counters against a different configuration.
	current, err := load(db, id)
	if err != nil || current.Status != s.Status || current.Pending != nil || current.Retiring != nil ||
		current.HostID != s.HostID || current.Generation != s.Generation || current.Pair.Token != p.Token ||
		current.Pair.Proxy != p.Proxy || current.Applied.Number != rev.Number || current.Applied.Marker != rev.Marker ||
		current.Applied.Hash != rev.Hash {
		out.Status = "not_synced"
		out.Routes = []ObservedRoute{}
		out.Skipped, out.Truncated = 0, false
		return out
	}
	out.Status = "ok"
	if out.Truncated || out.Skipped > 0 {
		out.Status = "partial"
	}
	return out
}
