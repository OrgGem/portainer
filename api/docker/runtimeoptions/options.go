// Package runtimeoptions handles additional Docker resources selected by a
// Portainer administrator for the managed Vector and HAProxy containers.
package runtimeoptions

import (
	"context"
	"errors"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/api/types/volume"
)

type Options struct {
	Network   string     `json:",omitempty"`
	NetworkID string     `json:",omitempty"`
	Mounts    []Mount    `json:",omitempty"`
	Env       []Variable `json:",omitempty"`
}
type Mount struct {
	Type     string
	Source   string
	Target   string
	ReadOnly bool
}
type Variable struct {
	Name  string
	Value string `json:",omitempty"`
	Keep  bool   `json:",omitempty"`
}

type Inspector interface {
	NetworkInspect(context.Context, string, network.InspectOptions) (network.Inspect, error)
	VolumeInspect(context.Context, string) (volume.Volume, error)
}

var resource = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,254}$`)
var envKey = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,127}$`)

// Public returns a detached view. Clients retain an existing variable by
// resubmitting its name with Keep, or replace it with an explicit value.
func (o *Options) Public() *Options {
	if o == nil {
		return nil
	}
	view := *o
	view.Mounts = slices.Clone(o.Mounts)
	view.Env = slices.Clone(o.Env)
	for i, entry := range view.Env {
		view.Env[i] = Variable{Name: entry.Name, Keep: true}
	}
	return &view
}

func clean(p string) bool {
	return len(p) <= 1024 && path.IsAbs(p) && p != "/" && path.Clean(p) == p && !strings.ContainsAny(p, "\x00\r\n")
}
func overlaps(a, b string) bool {
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}
func reserved(p string, targets ...string) bool {
	return slices.ContainsFunc(targets, func(q string) bool { return overlaps(p, q) })
}
func managedVolume(s string) bool {
	return strings.HasPrefix(s, "portainer-traffic-") || strings.HasPrefix(s, "portainer-vector-") || s == "portainer_data"
}

// Resolve runs against the selected daemon, never the Portainer server's
// filesystem. An omitted object retains the previous options. {} clears them.
func Resolve(ctx context.Context, d Inspector, input, old *Options) (*Options, error) {
	if input == nil {
		input = old
	}
	if input == nil {
		return nil, nil
	}
	o := *input
	if len(o.Mounts) > 16 || len(o.Env) > 64 {
		return nil, errors.New("choose at most 16 mounts and 64 environment variables")
	}
	if o.Network == "" && o.NetworkID != "" {
		return nil, errors.New("network name required")
	}
	if o.Network != "" {
		if !resource.MatchString(o.Network) || strings.HasPrefix(o.Network, "portainer-ingress-pt-") {
			return nil, errors.New("select an application bridge network")
		}
		n, err := d.NetworkInspect(ctx, o.Network, network.InspectOptions{})
		if err != nil || n.ID == "" || n.Name != o.Network || n.Driver != "bridge" || n.Scope != "local" || n.ConfigOnly || n.Ingress || o.NetworkID != "" && o.NetworkID != n.ID {
			return nil, errors.New("the selected local bridge network is missing, changed or incompatible")
		}
		o.NetworkID = n.ID
	}
	for i, m := range o.Mounts {
		if !clean(m.Target) || reserved(m.Target, "/config", "/exports", "/var/lib/vector", "/conf", "/bridge", "/ctl", "/tmp", "/run", "/var/run", "/proc", "/sys", "/dev", "/bin", "/sbin", "/lib", "/lib64", "/usr", "/etc/ld.so.preload", "/etc/ld.so.conf", "/etc/passwd", "/etc/shadow") {
			return nil, errors.New("use an absolute mount target outside system and managed container paths")
		}
		if slices.ContainsFunc(o.Mounts[:i], func(prev Mount) bool { return overlaps(m.Target, prev.Target) }) {
			return nil, errors.New("mount targets cannot overlap")
		}
		switch m.Type {
		case "bind":
			if !clean(m.Source) || reserved(m.Source, "/proc", "/dev", "/sys", "/run", "/var/run", "/var/lib/docker", "/var/lib/containerd") || strings.HasSuffix(m.Source, ".sock") {
				return nil, errors.New("use an existing absolute path on the Docker host outside system and Docker runtime directories")
			}
		case "volume":
			if !resource.MatchString(m.Source) || managedVolume(m.Source) {
				return nil, errors.New("select an existing, unmanaged Docker volume")
			}
			v, err := d.VolumeInspect(ctx, m.Source)
			if err != nil || v.Name != m.Source {
				return nil, errors.New("a selected Docker volume is unavailable on this host")
			}
		default:
			return nil, errors.New("choose a Docker volume or host bind mount")
		}
	}
	o.Env = slices.Clone(input.Env)
	keys := map[string]bool{}
	for i, entry := range o.Env {
		name := entry.Name
		if !envKey.MatchString(name) || keys[name] || strings.HasPrefix(name, "LD_") || strings.HasPrefix(name, "VECTOR_CONFIG") || strings.HasPrefix(name, "HAPROXY_") || slices.Contains([]string{"PATH", "ENV", "BASH_ENV", "DOCKER_HOST", "VECTOR_DATA_DIR", "VECTOR_WATCH_CONFIG", "VECTOR_REQUIRE_HEALTHY"}, name) {
			return nil, errors.New("use unique, valid environment variable names outside managed runtime settings")
		}
		keys[name] = true
		if entry.Keep {
			if old == nil || entry.Value != "" {
				return nil, errors.New("cannot reuse that environment variable")
			}
			index := slices.IndexFunc(old.Env, func(v Variable) bool { return v.Name == name })
			if index < 0 {
				return nil, errors.New("saved environment variable changed, refresh before applying")
			}
			o.Env[i] = old.Env[index]
		}
		if len(o.Env[i].Value) > 4096 || strings.ContainsRune(o.Env[i].Value, 0) {
			return nil, errors.New("invalid environment variable value or length")
		}
	}
	// Canonicalize empty lists so the redacted preflight receipt survives
	// a JSON round trip even if the user removed the last row.
	if len(o.Env) == 0 {
		o.Env = nil
	}
	if len(o.Mounts) == 0 {
		o.Mounts = nil
	}
	return &o, nil
}

// Apply is deliberately limited to the main container. No user resource
// belongs to the managed volume cleanup or helper lifecycle.
func (o *Options) Apply(c *container.Config, h *container.HostConfig) {
	if o == nil {
		return
	}
	if o.Network != "" {
		h.NetworkMode = container.NetworkMode(o.NetworkID)
	}
	for _, entry := range o.Env {
		c.Env = slices.DeleteFunc(c.Env, func(v string) bool { return strings.HasPrefix(v, entry.Name+"=") })
		c.Env = append(c.Env, entry.Name+"="+entry.Value)
	}
	for _, m := range o.Mounts {
		extra := mount.Mount{Type: mount.Type(m.Type), Source: m.Source, Target: m.Target, ReadOnly: m.ReadOnly}
		if m.Type == "volume" {
			extra.VolumeOptions = &mount.VolumeOptions{NoCopy: true}
		}
		h.Mounts = append(h.Mounts, extra)
	}
}

func (o *Options) Matches(v container.InspectResponse) bool {
	if o == nil {
		return true
	}
	if v.ContainerJSONBase == nil || v.Config == nil {
		return false
	}
	if o.Network != "" {
		if v.HostConfig == nil || string(v.HostConfig.NetworkMode) != o.NetworkID {
			return false
		}
		if v.State != nil && v.State.Running && (v.NetworkSettings == nil || v.NetworkSettings.Networks[o.Network] == nil || v.NetworkSettings.Networks[o.Network].NetworkID != o.NetworkID) {
			return false
		}
	}
	for _, entry := range o.Env {
		if !slices.Contains(v.Config.Env, entry.Name+"="+entry.Value) {
			return false
		}
	}
	for _, m := range o.Mounts {
		if !slices.ContainsFunc(v.Mounts, func(a container.MountPoint) bool {
			return string(a.Type) == m.Type && a.Destination == m.Target && a.RW != m.ReadOnly && (m.Type == "volume" && a.Name == m.Source || m.Type == "bind" && a.Source == m.Source)
		}) {
			return false
		}
	}
	return true
}
