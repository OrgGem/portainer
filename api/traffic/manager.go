package traffic

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/containerd/errdefs"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
	"github.com/google/uuid"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/dataservices/endpoint"
	"github.com/portainer/portainer/api/docker/runtimeoptions"
	"github.com/portainer/portainer/api/traffic/protocol"
)

type Request struct {
	ProposalID     string
	Deployments    map[string]string
	Accepted       chan<- string `json:"-"`
	Action, HostID string
	Generation     int
	Gateway        Gateway
	Verified       Pair
	Pull           bool
	Routes         []Route
	Proxies        []ProxyRoute `json:",omitempty"`
	Revision       int
}

type portBind struct {
	addr string
	port int
}

func checkDockerPortConflicts(rows []container.Summary, ignoreOwner string, binds []portBind) error {
	for _, c := range rows {
		if ignoreOwner != "" && c.Labels[owner] == ignoreOwner {
			continue
		}
		for _, port := range c.Ports {
			if port.Type != "tcp" || port.PublicPort == 0 {
				continue
			}
			for _, b := range binds {
				if b.port <= 0 || int(port.PublicPort) != b.port {
					continue
				}
				if port.IP == b.addr || port.IP == "" || port.IP == "0.0.0.0" || port.IP == "::" || b.addr == "0.0.0.0" {
					return fmt.Errorf("requested port %d is already in use", b.port)
				}
			}
		}
	}
	return nil
}

type State struct {
	Proposals                   []Proposal
	Audit                       []AuditEvent
	HostID, Status, OperationID string
	Generation, Version         int
	Pair                        Pair
	Retiring                    *Pair
	Applied                     Revision
	Pending                     *Revision
	Draft                       []Route
	DraftProxies                []ProxyRoute
	History                     []Revision
	Reload                      string
}

type View struct {
	Certificates []Certificate
	CanaryHealth map[string]protocol.Backend
	ProxyHealth  map[string]protocol.Backend `json:",omitempty"`
	Candidate    *Revision
	State
	Sources          []Source
	Images           []string
	Health           map[string]protocol.Backend
	Preview, Problem string
	Running          bool
	// Forgettable marks a record whose registered Docker host is unavailable.
	Forgettable bool `json:",omitempty"`
}

var locks sync.Map

func Lock(id portainer.EndpointID) func() {
	v, _ := locks.LoadOrStore(id, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

func load(db portainer.Connection, id portainer.EndpointID) (State, error) {
	var s State
	err := db.GetObject(portainer.TrafficBucket, portainer.TrafficKey(id), &s)
	if dataservices.IsErrObjectNotFound(err) {
		return State{Status: "Not installed"}, nil
	}
	return s, err
}

// Operation reads the durable snapshot without waiting for the engine lock
// or starting a helper. A pending write is reconciled by the gateway view.
func Operation(db portainer.Connection, id portainer.EndpointID, op string) (string, bool) {
	state, err := load(db, id)
	if err != nil || op == "" {
		return "", false
	}
	if state.OperationID == op {
		if state.Pending != nil && time.Since(time.Unix(state.Pending.Created, 0)) > 2*time.Minute {
			return "Unknown", true
		}
		return state.Status, true
	}
	for _, r := range state.History {
		if r.Marker == op {
			return "Applied", true
		}
	}
	return "", false
}

func CanDelete(db portainer.Connection, id portainer.EndpointID, stack portainer.StackID) error {
	s, err := load(db, id)
	if err != nil {
		return err
	}
	active := func(r Route) bool { return !r.Disabled && strings.HasPrefix(r.Source, fmt.Sprintf("%d/", stack)) }
	if slices.ContainsFunc(s.Applied.Routes, active) || s.Pending != nil && slices.ContainsFunc(s.Pending.Routes, active) {
		return errors.New("Disable or remove this stack's active Traffic routes and verify sync before deletion")
	}
	return nil
}

func (e engine) store(s *State, remove bool) error {
	db := e.ds.Connection()
	key := portainer.TrafficKey(e.ep.ID)
	claim := []byte("host/" + s.HostID)
	return db.UpdateTx(func(tx portainer.Transaction) error {
		var cur portainer.Endpoint
		if err := tx.GetObject(endpoint.BucketName, db.ConvertToKey(int(e.ep.ID)), &cur); err != nil || cur.Type != e.ep.Type || cur.URL != e.ep.URL {
			return errors.New("environment changed")
		}
		var id portainer.EndpointID
		err := tx.GetObject(portainer.TrafficBucket, claim, &id)
		if err != nil && !dataservices.IsErrObjectNotFound(err) {
			return err
		}
		if id != 0 && id != e.ep.ID {
			return errors.New("Docker host already managed by another environment")
		}
		if remove {
			if len(s.History) > 0 {
				if err := tx.UpdateObject(portainer.TrafficBucket, []byte("archive/"+s.HostID), s.History); err != nil {
					return err
				}
			}
			if err := tx.DeleteObject(portainer.TrafficBucket, claim); err != nil {
				return err
			}
			return tx.DeleteObject(portainer.TrafficBucket, key)
		}
		if err := tx.UpdateObject(portainer.TrafficBucket, claim, e.ep.ID); err != nil {
			return err
		}
		return tx.UpdateObject(portainer.TrafficBucket, key, s)
	})
}

type sample struct {
	at     time.Time
	result report
	err    error
}

var samples sync.Map
var checks sync.Map

type proof struct {
	pair              Pair
	host              string
	actor, generation int
	at                time.Time
}

func (e engine) inspect(v *View, force bool) error {
	running, err := e.verify(v.Pair)
	if err != nil {
		return err
	}
	v.Running = running
	if !running {
		v.Status = "Stopped"
		return nil
	}
	key := v.Pair.Token
	var snap sample
	if old, ok := samples.Load(key); ok {
		snap = old.(sample)
	}
	if force || time.Since(snap.at) >= 30*time.Second {
		e.cleanExitedHelpers(v.Pair)
		current := v.Applied
		if v.Pending != nil {
			current = *v.Pending
		}
		cfg, err := Render(current)
		if err != nil {
			return err
		}
		r, err := e.run(v.Pair, job{Current: cfg, Marker: current.Marker})
		snap = sample{time.Now(), r, err}
		samples.Store(key, snap)
	}
	if snap.err != nil {
		if v.Pending != nil && time.Since(time.Unix(v.Pending.Created, 0)) > 2*time.Minute {
			// A disconnected caller may have lost the result before commit.
			// Clear pending only after the old file, worker and version agree.
			cfg, err := Render(v.Applied)
			if err == nil {
				prev, checkErr := e.run(v.Pair, job{Current: cfg, Marker: v.Applied.Marker})
				if checkErr == nil && prev.Version == v.Version {
					v.Pending = nil
					v.Status = "Previous revision verified"
					_ = e.detachUnused(v.Pair, v.Applied.Routes)
					samples.Store(key, sample{time.Now(), prev, nil})
					return e.store(&v.State, false)
				}
			}
		}
		return snap.err
	}
	if v.Pending != nil {
		if snap.result.Version != v.Version+1 {
			return errors.New("pending version unconfirmed")
		}
		return e.confirm(v, snap.result, *v.Pending)
	}
	if snap.result.Version != v.Version {
		return errors.New("configuration drift detected")
	}
	v.Status = "Synced"
	v.Health = snap.result.Health
	return nil
}

func (e engine) confirm(v *View, r report, rev Revision) error {
	cfg, err := Render(rev)
	if err != nil {
		return err
	}
	rev.Hash = fmt.Sprintf("%x", sha256.Sum256([]byte(cfg)))
	now := time.Now().Unix()
	if now < rev.Created {
		now = rev.Created
	}
	rev.ConfirmedAt = now
	v.Version = r.Version
	v.Reload = r.Reload
	v.Applied = rev
	v.Pending = nil
	v.Status = "Synced"
	v.Running = true
	v.Health = r.Health
	if rev.ProposalID != "" {
		v.Proposals = slices.DeleteFunc(v.Proposals, func(p Proposal) bool { return p.ID == rev.ProposalID })
	}
	record(&v.State, rev.Actor, "confirm", rev.Marker, "Synced")
	v.History = append([]Revision{rev}, v.History...)
	if len(v.History) > 20 {
		v.History = v.History[:20]
	}
	v.Draft = nil
	v.DraftProxies = nil
	samples.Store(v.Pair.Token, sample{time.Now(), r, nil})
	if err := e.store(&v.State, false); err != nil {
		return err
	}
	return e.detachUnused(v.Pair, rev.Routes)
}

func (e engine) apply(v *View, rev Revision, accepted chan<- string) error {
	cfg, err := Render(rev)
	if err != nil {
		return err
	}
	current, err := Render(v.Applied)
	if err != nil {
		return err
	}
	if err = e.stageCertificates(v.Pair, rev, false); err != nil {
		return err
	}
	if err = e.connect(v.Pair, rev.Routes, v.Sources, false); err != nil {
		_ = e.detachUnused(v.Pair, v.Applied.Routes)
		return err
	}
	rev.Hash = fmt.Sprintf("%x", sha256.Sum256([]byte(cfg)))
	v.Status = "Applying"
	v.Pending = &rev
	if err = e.store(&v.State, false); err != nil {
		_ = e.detachUnused(v.Pair, v.Applied.Routes)
		return err
	}
	if accepted != nil {
		accepted <- v.OperationID
	}
	samples.Delete(v.Pair.Token)
	r, err := e.run(v.Pair, job{Current: current, Next: cfg, Version: v.Version, Marker: rev.Marker})
	if err == nil {
		return e.confirm(v, r, rev)
	}
	if strings.HasPrefix(err.Error(), "precondition:") {
		v.Pending = nil
		v.Status = "Drift detected"
		if saveErr := e.store(&v.State, false); saveErr != nil {
			return saveErr
		}
		_ = e.detachUnused(v.Pair, v.Applied.Routes)
		return err
	}
	// A timeout may follow the actual commit. Never roll back an unknown state.
	if strings.HasPrefix(err.Error(), "validate:") || err.Error() == "reload failed" {
		prev, checkErr := e.run(v.Pair, job{Current: current, Marker: v.Applied.Marker})
		if checkErr == nil && prev.Version == v.Version {
			_ = e.detachUnused(v.Pair, v.Applied.Routes)
			v.Status = "Rolled back"
			v.Pending = nil
			if saveErr := e.store(&v.State, false); saveErr != nil {
				return saveErr
			}
		}
	}
	return err
}

func (e engine) pause(p Pair) error {
	for _, id := range []string{p.API, p.Proxy} {
		if id == "" {
			continue
		}
		c, err := e.ContainerInspect(e.Context, id)
		if errdefs.IsNotFound(err) {
			continue
		}
		if err != nil {
			return err
		}
		if c.Config.Labels[owner] != p.Token || c.ID != id {
			return errors.New("gateway ownership changed")
		}
		if err := e.ContainerStop(e.Context, id, container.StopOptions{}); err != nil {
			return err
		}
	}
	return nil
}

// The client echoes the redacted receipt. Compare the resolved settings,
// including changed variable values, against the server-side proof.
func (p proof) matches(receipt, candidate Pair) bool {
	return reflect.DeepEqual(p.pair.public(), receipt) && p.pair.ProxyID == candidate.ProxyID &&
		p.pair.APIID == candidate.APIID && p.pair.Helper == candidate.Helper && reflect.DeepEqual(p.pair.Gateway, candidate.Gateway)
}

func (p Pair) public() Pair {
	p.Runtime = p.Runtime.Public()
	return p
}

func Execute(ctx context.Context, ds dataservices.DataStore, ep *portainer.Endpoint, d *client.Client, req Request, actor int) (View, error) {
	v, err := execute(ctx, ds, ep, d, req, actor)
	v.Pair = v.Pair.public()
	if v.Retiring != nil {
		retiring := v.Retiring.public()
		v.Retiring = &retiring
	}
	return v, err
}

// forget drops the record of a gateway whose registered Docker host is gone, so
// the environment can be changed or removed. It never touches Docker.
func (e engine) forget(v View, req Request, hostPresent bool) (View, error) {
	if v.HostID == "" {
		return v, errors.New("no gateway is registered")
	}
	if hostPresent {
		return v, errors.New("the registered Docker host is available, use Uninstall instead")
	}
	if req.HostID != v.HostID || req.Generation != v.Generation {
		return v, errors.New("host or gateway changed, refresh first")
	}
	if err := e.store(&v.State, true); err != nil {
		return v, err
	}
	samples.Delete(v.Pair.Token)
	return View{State: State{Status: "Not installed"}}, nil
}

func execute(ctx context.Context, ds dataservices.DataStore, ep *portainer.Endpoint, d *client.Client, req Request, actor int) (View, error) {
	unlock := Lock(ep.ID)
	defer unlock()
	s, err := load(ds.Connection(), ep.ID)
	v := View{State: s}
	if err != nil {
		return v, err
	}
	e := engine{d, ctx, ds, ep}
	info, err := d.Info(ctx)
	reachable := err == nil && info.ID != ""
	replaced := reachable && s.HostID != "" && s.HostID != info.ID
	if req.Action == "forget" {
		return e.forget(v, req, reachable && !replaced)
	}
	view := req.Action == "status" || req.Action == "summary"
	if !reachable {
		if view && s.HostID != "" {
			v.Status = "Unknown"
			v.Problem = "Docker host unavailable. Traffic may still be running."
			v.Forgettable = true
			return v, nil
		}
		return v, errors.New("Docker host unavailable")
	}
	if replaced && view {
		v.Status = "Unknown"
		v.Problem = "Registered Docker host changed. Traffic on the previous host may still be running."
		v.Forgettable = true
		return v, nil
	}
	if info.OSType != "linux" || info.Swarm.LocalNodeState != "inactive" {
		return v, errors.New("Linux Docker Standalone required")
	}
	if replaced {
		return v, errors.New("registered Docker host changed")
	}
	v.HostID = info.ID
	if req.Action == "images" {
		v.Images, err = e.choices()
		return v, err
	}
	if req.Action == "status" || req.Action == "preview" || req.Action == "apply" || req.Action == "rollback" || req.Action == "repair" || req.Action == "change-images" {
		v.Sources, err = e.sources()
		if err != nil {
			return v, err
		}
	}
	installed := s.Pair.Token != ""
	if s.Retiring != nil {
		if err = e.cleanup(*s.Retiring); err != nil {
			return v, err
		}
		v.Retiring = nil
		if err = e.store(&v.State, false); err != nil {
			return v, err
		}
	}
	if req.Action == "status" || req.Action == "summary" {
		if req.Action == "status" {
			v.Certificates = certificates(ep.ID)
		}
		if installed {
			if err = e.inspect(&v, false); err != nil {
				v.Status = "Unknown"
				v.Problem = err.Error()
				if strings.Contains(v.Problem, "drift") {
					v.Status = "Drift detected"
				}
			}
		}
		return v, nil
	}
	if req.HostID != info.ID || req.Generation != s.Generation {
		return v, errors.New("host or gateway changed, refresh first")
	}
	v.OperationID = uuid.NewString()
	mutating := req.Action != "preview" && req.Action != "preflight"
	if mutating {
		v.Generation++
		record(&v.State, actor, req.Action, v.OperationID, "Requested")
	}
	if req.ProposalID != "" && (req.Action == "apply" || req.Action == "preview") {
		req.Routes, err = e.review(s, req.ProposalID, actor)
		if err != nil {
			return v, err
		}
		req.Proxies = slices.Clone(s.Applied.Proxies)
	}
	if req.Action == "draft" || req.Action == "preview" || req.Action == "apply" {
		defaultUpstreamVerify(req.Proxies)
	}
	rev := hydrateRevision(Revision{
		Marker:  v.OperationID,
		Routes:  req.Routes,
		Proxies: req.Proxies,
		Actor:   actor,
		Number:  s.Applied.Number + 1,
		Created: time.Now().Unix(),
	}, s.Pair.Gateway)
	switch req.Action {
	case "preview":
		if !installed {
			return v, errors.New("install HAProxy first")
		}
		v.Preview, err = Render(rev)
		if err != nil {
			return v, err
		}
		if binds := dedicatedProxyBinds(rev); len(binds) > 0 {
			rows, listErr := e.ContainerList(ctx, container.ListOptions{})
			if listErr != nil {
				return v, listErr
			}
			if err = checkDockerPortConflicts(rows, s.Pair.Token, binds); err != nil {
				return v, err
			}
		}
		if err = e.stageCertificates(s.Pair, rev, true); err != nil {
			return v, err
		}
		rev.Deployments = deployments(rev.Routes, v.Sources)
		v.Candidate = &rev
		return v, nil
	case "preflight", "install", "change-images":
		if installed && req.Action == "install" {
			return v, errors.New("gateway already installed")
		}
		rows, err := e.ContainerList(ctx, container.ListOptions{})
		if err != nil {
			return v, err
		}
		for _, c := range rows {
			if c.Labels[owner] != "" && c.Labels[owner] != s.Pair.Token && c.Labels["io.portainer.traffic.role"] == "proxy" && (len(c.Ports) > 0 || c.HostConfig.NetworkMode == "host") {
				return v, errors.New("Docker host already has a gateway")
			}
		}
		gwBinds := []portBind{{addr: req.Gateway.Address, port: req.Gateway.Port}}
		if req.Gateway.HTTPSPort > 0 {
			gwBinds = append(gwBinds, portBind{addr: req.Gateway.Address, port: req.Gateway.HTTPSPort})
		}
		if err = checkDockerPortConflicts(rows, s.Pair.Token, gwBinds); err != nil {
			return v, errors.New("requested LAN port is in use")
		}
		req.Gateway.Runtime, err = runtimeoptions.Resolve(ctx, d, req.Gateway.Runtime, s.Pair.Runtime)
		if err != nil {
			return v, err
		}
		p, err := e.resolve(req.Gateway, req.Pull && req.Action == "preflight")
		if err != nil {
			return v, err
		}
		if installed {
			migrated := hydrateRevision(s.Applied, p.Gateway)
			if _, err = Render(migrated); err != nil {
				return v, err
			}
			if binds := dedicatedProxyBinds(migrated); len(binds) > 0 {
				if err = checkDockerPortConflicts(rows, s.Pair.Token, binds); err != nil {
					return v, err
				}
			}
		}
		rev.Routes = nil
		rev.Proxies = nil
		rev = hydrateRevision(rev, p.Gateway)
		if req.Action == "preflight" {
			// Preflight runs in an isolated NetworkMode="none" container; bind :8080 inside the sandbox.
			preflightRev := rev
			preflightRev.NetworkMode = ""
			defer func() {
				_ = e.cleanupDetached(p)
			}()
			r, err := e.boot(&p, preflightRev, false)
			if err != nil {
				return v, err
			}
			cfg, _ := Render(preflightRev)
			preflightRev.Marker = uuid.NewString()
			next, _ := Render(preflightRev)
			_, err = e.run(p, job{Current: cfg, Next: next, Version: r.Version, Marker: preflightRev.Marker})
			if err == nil {
				checks.Store(ep.ID, proof{p, info.ID, actor, s.Generation, time.Now()})
			}
			v.Pair = p
			return v, err
		}
		saved, _ := checks.Load(ep.ID)
		check, ok := saved.(proof)
		if !ok || check.host != info.ID || check.actor != actor || check.generation != s.Generation || time.Since(check.at) > 10*time.Minute || !check.matches(req.Verified, p) {
			return v, errors.New("check image compatibility again before installation")
		}
		checks.Delete(ep.ID)
		if req.Action == "change-images" {
			return v, e.replace(&v, p)
		}
		v.Pair = p
		v.Status = "Installing"
		if err = e.store(&v.State, false); err != nil {
			return v, err
		}
		r, err := e.boot(&v.Pair, rev, true)
		if err != nil {
			if cleanupErr := e.cleanupDetached(v.Pair); cleanupErr == nil {
				_ = e.store(&v.State, true)
			} else {
				_ = e.store(&v.State, false)
			}
			return v, err
		}
		err = e.confirm(&v, r, rev)
		return v, err
	}
	if !installed {
		return v, errors.New("install HAProxy first")
	}
	if req.Action == "draft" && s.Pending == nil {
		if err = validate(req.Routes); err != nil {
			return v, err
		}
		if s.Pair.EffectiveNetworkMode() == NetworkModeHost && slices.ContainsFunc(req.Routes, func(r Route) bool { return !r.Disabled }) {
			return v, errors.New("Compose ingress routes require bridge network mode; use Inbound/Outbound proxy rules in host mode")
		}
		if err = validateProxies(rev); err != nil {
			return v, err
		}
		v.Draft = req.Routes
		v.DraftProxies = req.Proxies
		return v, e.store(&v.State, false)
	}
	if s.Pending != nil && req.Action != "start" && req.Action != "restart" && req.Action != "stop" {
		return v, errors.New("verify pending change first")
	}
	if req.Action == "reject" {
		i := slices.IndexFunc(s.Proposals, func(p Proposal) bool { return p.ID == req.ProposalID })
		if i < 0 {
			return v, errors.New("proposal unavailable")
		}
		v.Proposals = slices.Delete(v.Proposals, i, i+1)
		v.Audit[0].Result = "Rejected"
		v.Audit[0].Operation = req.ProposalID
		return v, e.store(&v.State, false)
	}
	if req.Action == "repair" || req.Action == "start" || req.Action == "restart" {
		if _, err := runtimeoptions.Resolve(ctx, d, nil, s.Pair.Runtime); err != nil {
			return v, err
		}
	}
	if req.Action == "repair" {
		p := s.Pair
		p.Token = uuid.NewString()
		p.Proxy = ""
		p.API = ""
		return v, e.replace(&v, p)
	}
	if req.Action == "remove" {
		if slices.ContainsFunc(s.Applied.Routes, func(r Route) bool { return !r.Disabled }) || slices.ContainsFunc(s.Applied.Proxies, func(p ProxyRoute) bool { return !p.Disabled }) {
			return v, errors.New("disable all active routes and proxy rules before removing the gateway")
		}
		if err = e.cleanup(v.Pair); err != nil {
			return v, err
		}
		samples.Delete(s.Pair.Token)
		return View{}, e.store(&v.State, true)
	}
	v.Running, err = e.verify(s.Pair)
	if err != nil && req.Action != "stop" && !errors.Is(err, errPartial) {
		return v, err
	}
	switch req.Action {
	case "restart", "stop", "start":
		if req.Action != "start" {
			if err = e.pause(s.Pair); err != nil {
				return v, err
			}
		}
		if req.Action == "stop" {
			v.Status = "Stopped"
			v.Running = false
		} else {
			for _, id := range []string{s.Pair.Proxy, s.Pair.API} {
				if err = e.start(id); err != nil {
					return v, err
				}
			}
			if err = e.inspect(&v, true); err != nil {
				return v, err
			}
		}
		return v, e.store(&v.State, false)
	case "apply", "rollback":
		if !v.Running {
			return v, errors.New("start both gateway components first")
		}
		if req.Action == "rollback" {
			i := slices.IndexFunc(s.History, func(r Revision) bool { return r.Number == req.Revision })
			if i < 0 {
				return v, errors.New("revision unavailable")
			}
			rev.Routes = s.History[i].Routes
			rev.Proxies = s.History[i].Proxies
		}
		if req.Action == "apply" {
			rev.ProposalID = req.ProposalID
		}
		if binds := dedicatedProxyBinds(rev); len(binds) > 0 {
			rows, listErr := e.ContainerList(ctx, container.ListOptions{})
			if listErr != nil {
				return v, listErr
			}
			if err = checkDockerPortConflicts(rows, s.Pair.Token, binds); err != nil {
				return v, err
			}
		}
		rev.Deployments = deployments(rev.Routes, v.Sources)
		if req.Deployments != nil && !maps.Equal(req.Deployments, rev.Deployments) {
			return v, errors.New("deployed service revision changed, preview again")
		}
		err = e.apply(&v, rev, req.Accepted)
		return v, err
	}
	return v, errors.New("unsupported gateway action")
}

// MapHealth translates internal backend names to the public route and proxy identity.
func (v *View) MapHealth() {
	if v.Health == nil {
		return
	}
	raw := v.Health
	counts := map[string]protocol.Backend{}
	v.CanaryHealth = map[string]protocol.Backend{}
	v.ProxyHealth = map[string]protocol.Backend{}
	for _, route := range v.Applied.Routes {
		if !route.Disabled {
			counts[route.Host+route.Path] = raw[backend(route)]
			if route.Canary != "" {
				v.CanaryHealth[route.Host+route.Path] = raw[backend(route)+"_next"]
			}
		}
	}
	for _, px := range v.Applied.Proxies {
		if !px.Disabled {
			v.ProxyHealth[proxyKey(px)] = raw[proxyBackend(px)]
		}
	}
	v.Health = counts
}

func deployments(routes []Route, sources []Source) map[string]string {
	out := map[string]string{}
	for _, r := range routes {
		if r.Disabled {
			continue
		}
		for _, src := range sources {
			if src.ID == r.Source || src.ID == r.Canary {
				out[src.ID] = src.Commit
			}
		}
	}
	return out
}

type Summary struct {
	Installed        bool
	Status           string
	Routes, Degraded int
	Sessions, Errors uint64
}

func Registered(db portainer.Connection, id portainer.EndpointID) bool {
	s, err := load(db, id)
	return err == nil && s.Pair.Token != ""
}
func (v View) Summary() Summary {
	out := Summary{Installed: v.Pair.Token != "", Status: v.Status}
	for _, r := range v.Applied.Routes {
		if r.Disabled {
			continue
		}
		out.Routes++
		primary, next := v.Health[r.Host+r.Path], v.CanaryHealth[r.Host+r.Path]
		if v.Status == "Synced" && (r.Maintenance || r.CanaryPercent < 100 && primary.Healthy == 0 || r.CanaryPercent > 0 && next.Healthy == 0) {
			out.Degraded++
		}
		out.Sessions += primary.Sessions + next.Sessions
		out.Errors += primary.Errors + next.Errors
	}
	for _, px := range v.Applied.Proxies {
		if px.Disabled {
			continue
		}
		out.Routes++
		h := v.ProxyHealth[proxyKey(px)]
		if v.Status == "Synced" && proxyHasHealthCheck(px) && h.Healthy == 0 {
			out.Degraded++
		}
		out.Sessions += h.Sessions
		out.Errors += h.Errors
	}
	return out
}
