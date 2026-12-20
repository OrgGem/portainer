package traffic

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/distribution/reference"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/docker/go-connections/nat"
	"github.com/google/uuid"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/docker/images"
	"github.com/portainer/portainer/api/docker/runtimeoptions"
	"github.com/portainer/portainer/api/traffic/protocol"
)

var errPartial = errors.New("one gateway component is down, traffic may still be running")

const owner = "io.portainer.traffic.owner"

type Gateway struct {
	Runtime                       *runtimeoptions.Options `json:",omitempty"`
	NetworkMode                   string                  `json:",omitempty"`
	DNSServers                    string                  `json:",omitempty"`
	Address, ProxyImage, APIImage string
	Port, HTTPSPort               int
}

type Pair struct {
	Exportable bool
	Gateway
	Proxy, API, Helper, ProxyID, APIID, Token string
}

type engine struct {
	*client.Client
	context.Context
	ds dataservices.DataStore
	ep *portainer.Endpoint
}

type report = protocol.Report
type job = protocol.Job

func (e engine) sources() ([]Source, error) {
	ss, err := e.ds.Stack().ReadAll()
	if err != nil {
		return nil, err
	}
	rows, err := e.ContainerList(e.Context, container.ListOptions{})
	if err != nil {
		return nil, err
	}
	var out []Source
	for _, s := range ss {
		if s.Type != portainer.DockerComposeStack || s.EndpointID != e.ep.ID {
			continue
		}
		stack := fmt.Sprintf("%d/%d", s.ID, s.CreationDate)
		name := ingressNetwork(stack)
		services := map[string]*Source{}
		for _, row := range rows {
			svc := row.Labels["com.docker.compose.service"]
			id := stack + "/" + svc
			if strings.EqualFold(row.Labels["com.docker.compose.oneoff"], "true") || row.Labels["com.docker.compose.project"] != s.Name || !sourcePattern.MatchString(id) || row.NetworkSettings == nil {
				continue
			}
			t := services[svc]
			if t == nil {
				t = &Source{ID: id, Stack: s.Name, StackID: int(s.ID), Service: svc, Alias: alias(id), Network: name, Ready: true}
				t.Compose = fmt.Sprintf("services:\n  %q:\n    networks:\n      default: {}\n      ingress:\n        aliases: [%s]\nnetworks:\n  ingress:\n    name: %s\n", svc, t.Alias, name)
				if s.CurrentDeploymentInfo != nil {
					t.Commit = s.CurrentDeploymentInfo.ConfigHash
				}
				services[svc] = t
			}
			t.Replicas++
			for _, p := range row.Ports {
				if p.PublicPort != 0 {
					t.Published = true
				}
			}
			n := row.NetworkSettings.Networks[name]
			if n == nil || n.NetworkID == "" || t.Replicas > 16 {
				t.Ready = false
				continue
			}
			t.NetworkID = n.NetworkID
			// Docker's list response may omit network aliases.
			if !slices.Contains(n.Aliases, t.Alias) {
				v, err := e.ContainerInspect(e.Context, row.ID)
				if errdefs.IsNotFound(err) {
					t.Replicas--
					continue
				}
				if err != nil {
					return nil, err
				}
				if v.NetworkSettings == nil {
					t.Ready = false
					continue
				}
				a := v.NetworkSettings.Networks[name]
				if a == nil || !slices.Contains(a.Aliases, t.Alias) {
					t.Ready = false
				}
			}
		}
		for _, v := range services {
			if v.Replicas > 0 {
				out = append(out, *v)
			}
		}
	}
	slices.SortFunc(out, func(a, b Source) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

func ingressNetwork(stack string) string { return "portainer-ingress-" + alias(stack) }

// Detach retired ingress networks only once the new worker is serving traffic.
// Otherwise Compose cannot remove a network when a stack is deleted.
func (e engine) detachUnused(p Pair, routes []Route) error {
	if p.EffectiveNetworkMode() == NetworkModeHost {
		return nil
	}
	keep := map[string]bool{}
	for _, r := range routes {
		if !r.Disabled {
			keep[ingressNetwork(r.Source[:strings.LastIndex(r.Source, "/")])] = true
		}
	}
	proxy, err := e.ContainerInspect(e.Context, p.Proxy)
	if err != nil {
		return err
	}
	if proxy.NetworkSettings == nil {
		return errors.New("gateway network unavailable")
	}
	for name, n := range proxy.NetworkSettings.Networks {
		if strings.HasPrefix(name, "portainer-ingress-pt-") && !keep[name] {
			if err = e.NetworkDisconnect(e.Context, n.NetworkID, p.Proxy, false); err != nil {
				return err
			}
		}
	}
	return nil
}

func routeTargetRequirements(r Route) (needPrimary, needCanary bool) {
	if r.Disabled || r.Maintenance {
		return false, false
	}
	if r.Canary == "" {
		return true, false
	}
	if r.CanaryPercent <= 0 {
		return true, false
	}
	if r.CanaryPercent >= 100 {
		return false, true
	}
	return true, true
}

func (e engine) connect(p Pair, routes []Route, sources []Source, recovery bool) error {
	if p.EffectiveNetworkMode() == NetworkModeHost {
		if !recovery && slices.ContainsFunc(routes, func(r Route) bool { return !r.Disabled }) {
			return errors.New("Compose ingress routes require bridge network mode; use Inbound/Outbound proxy rules in host mode")
		}
		return nil
	}
	v, err := e.ContainerInspect(e.Context, p.Proxy)
	if err != nil {
		return err
	}
	if v.NetworkSettings == nil {
		return errors.New("gateway network unavailable")
	}
	attached := map[string]bool{}
	for _, n := range v.NetworkSettings.Networks {
		if n != nil && n.NetworkID != "" {
			attached[n.NetworkID] = true
		}
	}
	for _, r := range routes {
		if r.Disabled {
			continue
		}
		needPrimary, needCanary := routeTargetRequirements(r)
		if !recovery {
			if needPrimary && slices.IndexFunc(sources, func(s Source) bool { return s.ID == r.Source && s.Ready }) < 0 {
				return fmt.Errorf("service %s needs its ingress network and alias (1–16 replicas)", r.Source)
			}
			if needCanary && slices.IndexFunc(sources, func(s Source) bool { return s.ID == r.Canary && s.Ready }) < 0 {
				return fmt.Errorf("service %s needs its ingress network and alias (1–16 replicas)", r.Canary)
			}
		}
		netID := ""
		for _, candidate := range []string{r.Source, r.Canary} {
			if candidate == "" {
				continue
			}
			if i := slices.IndexFunc(sources, func(s Source) bool { return s.ID == candidate && s.NetworkID != "" }); i >= 0 {
				netID = sources[i].NetworkID
				break
			}
		}
		if netID == "" {
			netName := ingressNetwork(stackPart(r.Source))
			info, inspectErr := e.NetworkInspect(e.Context, netName, network.InspectOptions{})
			if inspectErr != nil {
				if errdefs.IsNotFound(inspectErr) && (recovery || (!needPrimary && !needCanary)) {
					continue
				}
				return inspectErr
			}
			netID = info.ID
		}
		if !attached[netID] {
			if err := e.NetworkConnect(e.Context, netID, p.Proxy, &network.EndpointSettings{}); err != nil {
				return err
			}
			attached[netID] = true
		}
	}
	return nil
}

func (e engine) choices() ([]string, error) {
	items, err := e.ImageList(e.Context, image.ListOptions{})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, img := range items {
		for _, ref := range append(img.RepoTags, img.RepoDigests...) {
			val := strings.ToLower(ref)
			if strings.Contains(val, "haproxy") || strings.Contains(val, "dataplane") || strings.Contains(val, "-dpa") {
				out = append(out, ref)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

func (e engine) resolve(g Gateway, pull bool) (Pair, error) {
	var p Pair
	g.NetworkMode = strings.TrimSpace(strings.ToLower(g.NetworkMode))
	if g.NetworkMode != "" && g.NetworkMode != NetworkModeBridge && g.NetworkMode != NetworkModeHost {
		return p, errors.New("select bridge or host network mode")
	}
	if g.NetworkMode == NetworkModeBridge {
		// Normalize explicit "bridge" to "" so preflight/install proofs match legacy bridge configs.
		g.NetworkMode = ""
	}
	g.DNSServers = strings.TrimSpace(g.DNSServers)
	if _, err := parseDNSServers(g.DNSServers); err != nil {
		return p, err
	}
	addr, err := netip.ParseAddr(g.Address)
	if g.EffectiveNetworkMode() == NetworkModeHost {
		if err != nil || !isValidHostBindAddr(g.Address) || g.Port < 1 || g.Port > 65535 || g.HTTPSPort < 0 || g.HTTPSPort > 65535 || g.HTTPSPort == g.Port {
			return p, errors.New("select 0.0.0.0, 127.0.0.1, or a private IPv4 address and distinct HTTP and optional HTTPS ports")
		}
		if g.Runtime != nil && (g.Runtime.Network != "" || g.Runtime.NetworkID != "") {
			return p, errors.New("host network mode cannot be combined with a custom Docker bridge network")
		}
	} else if err != nil || !addr.Is4() || !addr.IsPrivate() || g.Port < 1 || g.Port > 65535 || g.HTTPSPort < 0 || g.HTTPSPort > 65535 || g.HTTPSPort == g.Port {
		return p, errors.New("select a private IPv4 address and distinct HTTP and optional HTTPS ports")
	}
	if g.ProxyImage == "" {
		g.ProxyImage = "orggem/portainer-haproxy:3.4.9"
	}
	if g.APIImage == "" {
		g.APIImage = "orggem/portainer-dpa:3.4.9"
	}
	p.Gateway = g
	p.Token = uuid.NewString()
	helper := os.Getenv("PORTAINER_TRAFFIC_HELPER_IMAGE")
	if helper == "" {
		helper = "orggem/traffic-helper:1"
	}
	for _, target := range []struct {
		ref string
		dst *string
	}{{helper, &p.Helper}, {g.ProxyImage, &p.ProxyID}, {g.APIImage, &p.APIID}} {
		if _, err := reference.ParseNormalizedNamed(target.ref); err != nil {
			return p, fmt.Errorf("invalid image reference")
		}
		switch target.ref {
		case "orggem/traffic-helper:1", "orggem/portainer-haproxy:3.4.9", "orggem/portainer-dpa:3.4.9":
			// These are local build tags, not a published registry namespace.
		default:
			ensure := images.EnsureManagedImage
			if pull && target.dst != &p.Helper {
				ensure = images.PullManagedImage
			}
			if err := ensure(e.Context, e.Client, e.ds, target.ref); err != nil {
				return p, fmt.Errorf("image unavailable on target Docker host: %s", target.ref)
			}
		}
		img, err := e.ImageInspect(e.Context, target.ref)
		if err != nil {
			return p, fmt.Errorf("load %s on the target Docker host first", target.ref)
		}
		if img.Os != "linux" {
			return p, errors.New("Linux images required")
		}
		*target.dst = img.ID
	}
	return p, nil
}

func (p Pair) mounts(control, init bool) []mount.Mount {
	var mounts []mount.Mount
	for _, name := range []string{"conf", "bridge", "ctl"} {
		if !control && name == "ctl" {
			continue
		}
		mounts = append(mounts, mount.Mount{Type: mount.TypeVolume, Source: "portainer-traffic-" + p.Token + "-" + name, Target: "/" + name, ReadOnly: !init && name == "conf"})
	}
	return mounts
}

func (e engine) create(p Pair, role, img string, cmd []string, mounts []mount.Mount, env []string, live bool) (string, error) {
	h := &container.HostConfig{NetworkMode: "none", Mounts: mounts, CapDrop: []string{"ALL"}, SecurityOpt: []string{"no-new-privileges:true"}, ReadonlyRootfs: true, Tmpfs: map[string]string{"/tmp": "rw,nosuid,nodev,size=8m"}, LogConfig: container.LogConfig{Type: "json-file", Config: map[string]string{"max-size": "2m", "max-file": "2"}}}
	c := &container.Config{Image: img, Entrypoint: cmd, Cmd: []string{}, Env: env, Labels: map[string]string{owner: p.Token, "io.portainer.traffic.role": role, "io.portainer.log-export.exclude": "true"}}
	name := ""
	if role == "proxy" && live {
		if p.EffectiveNetworkMode() == NetworkModeHost {
			h.NetworkMode = "host"
			h.CapAdd = []string{"CAP_NET_BIND_SERVICE"}
			c.User = "0:0"
			p.Runtime.Apply(c, h)
			h.NetworkMode = "host"
		} else {
			h.NetworkMode = "bridge"
			p.Runtime.Apply(c, h)
			h.PortBindings = nat.PortMap{"8080/tcp": {{HostIP: p.Address, HostPort: strconv.Itoa(p.Port)}}}
			c.ExposedPorts = nat.PortSet{"8080/tcp": {}}
			if p.HTTPSPort > 0 {
				h.PortBindings["8443/tcp"] = []nat.PortBinding{{HostIP: p.Address, HostPort: strconv.Itoa(p.HTTPSPort)}}
				c.ExposedPorts["8443/tcp"] = struct{}{}
			}
		}
		// Only the public data plane may be selected as a Vector source.
		delete(c.Labels, "io.portainer.log-export.exclude")
	}
	if live && role != "helper" {
		name = "portainer-haproxy-" + p.Token[:8]
		if role == "api" {
			name += "-dpa"
		}
		h.RestartPolicy.Name = container.RestartPolicyUnlessStopped
	}
	res, err := e.ContainerCreate(e.Context, c, h, nil, nil, name)
	return res.ID, err
}

func (e engine) start(id string) error {
	return e.ContainerStart(e.Context, id, container.StartOptions{})
}

func (e engine) run(p Pair, j job) (report, error) {
	var r report
	data, err := json.Marshal(j)
	if err != nil {
		return r, err
	}
	id, err := e.create(p, "helper", p.Helper, []string{"/helper"}, p.mounts(true, j.Action == "init"), []string{"TRAFFIC_JOB=" + string(data)}, false)
	if err != nil {
		return r, err
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = e.ContainerRemove(ctx, id, container.RemoveOptions{Force: true})
	}()
	if err = e.start(id); err != nil {
		return r, err
	}
	done, fail := e.ContainerWait(e.Context, id, container.WaitConditionNotRunning)
	select {
	case <-e.Done():
		return r, e.Err()
	case <-fail:
		return r, errors.New("helper unavailable")
	case v, ok := <-done:
		if !ok || v.StatusCode != 0 {
			return r, errors.New("helper failed")
		}
	}
	logs, err := e.ContainerLogs(e.Context, id, container.LogsOptions{ShowStdout: true})
	if err != nil {
		return r, err
	}
	defer logs.Close()
	var buf bytes.Buffer
	if _, err = stdcopy.StdCopy(&buf, io.Discard, io.LimitReader(logs, 65536)); err != nil {
		return r, err
	}
	if err = json.Unmarshal(buf.Bytes(), &r); err != nil {
		return r, err
	}
	if r.Problem != "" {
		return r, errors.New(r.Problem)
	}
	return r, nil
}

// Preflight checks the exact HAProxy executable DPA will use to validate
// configs against the one that will serve them, even for custom images.
func (e engine) binaryHash(id string) (string, error) {
	stream, _, err := e.CopyFromContainer(e.Context, id, "/usr/sbin/haproxy")
	if err != nil {
		return "", err
	}
	defer stream.Close()
	r := tar.NewReader(stream)
	hdr, err := r.Next()
	if err != nil || !hdr.FileInfo().Mode().IsRegular() || hdr.Size <= 0 || hdr.Size > 128<<20 {
		return "", errors.New("expected HAProxy executable at /usr/sbin/haproxy")
	}
	digest := sha256.New()
	if _, err = io.Copy(digest, r); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", digest.Sum(nil)), nil
}

func (e engine) boot(p *Pair, rev Revision, live bool, beforeStart ...func(Pair) error) (report, error) {
	var r report
	cfg, err := Render(rev)
	if err != nil {
		return r, err
	}
	if _, err = e.run(*p, job{Action: "init", Current: cfg}); err != nil {
		return r, err
	}
	p.API, err = e.create(*p, "api", p.APIID, []string{"/ctl/start-dpa", "start-dpa"}, p.mounts(true, true), nil, live)
	if err != nil {
		return r, err
	}
	if err = e.stageCertificates(*p, rev, false); err != nil {
		return r, err
	}
	p.Exportable = live
	p.Proxy, err = e.create(*p, "proxy", p.ProxyID, []string{"/usr/sbin/haproxy", "-W", "-db", "-S", "/bridge/master.sock", "-f", "/conf/haproxy.cfg"}, p.mounts(false, false), nil, live)
	if err != nil {
		return r, err
	}
	for _, fn := range beforeStart {
		if fn != nil {
			if err = fn(*p); err != nil {
				return r, err
			}
		}
	}
	if err = e.start(p.Proxy); err != nil {
		return r, err
	}
	if err = e.start(p.API); err != nil {
		return r, err
	}
	if !live {
		proxy, err := e.binaryHash(p.Proxy)
		if err != nil {
			return r, err
		}
		validator, err := e.binaryHash(p.API)
		if err != nil {
			return r, err
		}
		if proxy != validator {
			return r, errors.New("HAProxy and DPA must contain identical HAProxy binaries")
		}
	} else if ok, err := e.verify(*p); err != nil || !ok {
		return r, errors.New("could not verify gateway containers")
	}
	return e.run(*p, job{Current: cfg, Marker: rev.Marker})
}

func (e engine) verify(p Pair) (bool, error) {
	running := 0
	for _, id := range []string{p.Proxy, p.API} {
		if id == "" {
			return false, errors.New("gateway missing")
		}
		v, err := e.ContainerInspect(e.Context, id)
		if err != nil {
			return false, err
		}
		if v.Config.Labels[owner] != p.Token || v.ID != id {
			return false, errors.New("gateway ownership changed")
		}
		control := id == p.API
		expected := p.ProxyID
		if control {
			expected = p.APIID
		}
		if v.Image != expected {
			return false, errors.New("gateway image drift")
		}
		for _, m := range p.mounts(control, control) {
			if !slices.ContainsFunc(v.Mounts, func(actual container.MountPoint) bool {
				return actual.Name == m.Source && actual.Destination == m.Target && actual.RW != m.ReadOnly
			}) {
				return false, errors.New("gateway volume drift")
			}
		}
		if !control {
			if !p.Runtime.Matches(v) {
				return false, errors.New("gateway container settings drift")
			}
			if p.EffectiveNetworkMode() == NetworkModeHost {
				if v.HostConfig.NetworkMode != "host" {
					return false, errors.New("gateway network mode drift")
				}
			} else {
				if v.HostConfig.NetworkMode == "host" {
					return false, errors.New("gateway network mode drift")
				}
				tlsPort := v.HostConfig.PortBindings["8443/tcp"]
				if p.HTTPSPort == 0 && len(tlsPort) > 0 || p.HTTPSPort != 0 && (len(tlsPort) != 1 || tlsPort[0].HostIP != p.Address || tlsPort[0].HostPort != strconv.Itoa(p.HTTPSPort)) {
					return false, errors.New("gateway HTTPS port drift")
				}
				port := v.HostConfig.PortBindings["8080/tcp"]
				if len(port) != 1 || port[0].HostIP != p.Address || port[0].HostPort != strconv.Itoa(p.Port) {
					return false, errors.New("gateway port drift")
				}
			}
		} else if v.HostConfig.NetworkMode != "none" {
			return false, errors.New("control network drift")
		}
		if v.State.Running && !v.State.Restarting {
			running++
		}
	}
	if running == 1 {
		return false, errPartial
	}
	return running == 2, nil
}

// Docker cannot auto-remove helpers before we have read their result. A
// disconnected Agent may miss the deferred removal. Retry only exited helpers
// belonging to this registration when the next runtime check is due.
func (e engine) cleanExitedHelpers(p Pair) {
	rows, err := e.ContainerList(e.Context, container.ListOptions{All: true, Filters: filters.NewArgs(
		filters.Arg("label", owner+"="+p.Token),
		filters.Arg("label", "io.portainer.traffic.role=helper"),
		filters.Arg("status", "exited"),
	)})
	if err != nil {
		return
	}
	for _, row := range rows {
		if row.Labels[owner] == p.Token && row.Labels["io.portainer.traffic.role"] == "helper" && row.ImageID == p.Helper {
			_ = e.ContainerRemove(e.Context, row.ID, container.RemoveOptions{})
		}
	}
}

func (e engine) cleanup(p Pair) error {
	if p.Token == "" {
		return errors.New("missing gateway identity")
	}
	// Include interrupted creations for which the ID was not yet persisted.
	rows, err := e.ContainerList(e.Context, container.ListOptions{All: true, Filters: filters.NewArgs(filters.Arg("label", owner+"="+p.Token))})
	if err != nil {
		return err
	}
	for _, row := range rows {
		id := row.ID
		if id == "" {
			continue
		}
		v, err := e.ContainerInspect(e.Context, id)
		if errdefs.IsNotFound(err) {
			continue
		}
		if err != nil {
			return err
		}
		if v.Config.Labels[owner] != p.Token || v.ID != id {
			return errors.New("unexpected gateway owner")
		}
		if err = e.ContainerRemove(e.Context, id, container.RemoveOptions{Force: true}); err != nil {
			return err
		}
	}
	for _, m := range p.mounts(true, true) {
		if err := e.VolumeRemove(e.Context, m.Source, false); err != nil && !errdefs.IsNotFound(err) {
			return err
		}
	}
	return nil
}

func (e engine) cleanupDetached(p Pair) error {
	clean, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	e.Context = clean
	return e.cleanup(p)
}

// replace stages a new pair with private volumes. Keep the stopped pair intact
// until the replacement's file and worker have been checked and committed.
func (e engine) replace(v *View, p Pair) error {
	old := v.Pair
	if old.Token == "" || v.Pending != nil || old.Address != p.Address || old.Port != p.Port || v.Applied.Marker == "" {
		return errors.New("replacement requires a registered gateway with no pending change and the original LAN binding")
	}
	for _, id := range []string{old.API, old.Proxy} {
		c, err := e.ContainerInspect(e.Context, id)
		if errdefs.IsNotFound(err) {
			continue
		}
		if err != nil {
			return err
		}
		if c.Config.Labels[owner] != old.Token || c.ID != id || c.State.Running {
			return errors.New("stop the registered gateway before maintenance")
		}
	}
	nextRev := hydrateRevision(v.Applied, p.Gateway)
	cfg, err := Render(nextRev)
	if err != nil {
		return err
	}
	newHash := fmt.Sprintf("%x", sha256.Sum256([]byte(cfg)))
	configChanged := newHash != v.Applied.Hash && v.Applied.Hash != ""
	nextRev.Hash = newHash
	if configChanged {
		nextRev.Number = v.Applied.Number + 1
		nextRev.Created = time.Now().Unix()
	}
	v.Retiring = &p
	if err := e.store(&v.State, false); err != nil {
		return err
	}
	r, err := e.boot(&p, nextRev, true, func(staged Pair) error {
		return e.connect(staged, nextRev.Routes, v.Sources, true)
	})
	if err != nil {
		if e.cleanupDetached(p) == nil {
			v.Retiring = nil
			_ = e.store(&v.State, false)
		}
		return err
	}
	if configChanged || nextRev.ConfirmedAt == 0 || nextRev.ConfirmedAt < nextRev.Created {
		now := time.Now().Unix()
		if now < nextRev.Created {
			now = nextRev.Created
		}
		nextRev.ConfirmedAt = now
	}
	v.Pair = p
	v.Applied = nextRev
	if configChanged {
		v.History = append([]Revision{nextRev}, v.History...)
		if len(v.History) > 20 {
			v.History = v.History[:20]
		}
	}
	if old.EffectiveNetworkMode() != NetworkModeHost && p.EffectiveNetworkMode() == NetworkModeHost {
		v.Draft = nil
		v.Proposals = nil
	}
	v.Retiring = &old
	v.Version = r.Version
	v.Status = "Synced"
	v.Reload = ""
	v.Running = true
	v.Health = r.Health
	samples.Store(p.Token, sample{at: time.Now(), result: r})
	if err = e.store(&v.State, false); err != nil {
		return err
	}
	samples.Delete(old.Token)
	if err = e.cleanupDetached(old); err != nil {
		return err
	}
	v.Retiring = nil
	return e.store(&v.State, false)
}
