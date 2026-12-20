package stacks

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/filesystem"
	"github.com/portainer/portainer/api/stacks/logexport"
	"github.com/portainer/portainer/api/stacks/stackconfig"
	"github.com/rs/zerolog/log"
)

var composeServiceName = regexp.MustCompile(`^[a-zA-Z0-9_-][a-zA-Z0-9_.-]{0,127}$`)

type exportTarget struct {
	elastic  *logexport.ElasticTarget
	search   *logexport.LokiTarget
	archive  *logexport.S3Target
	writer   *logexport.Archive
	endpoint *portainer.Endpoint
	rule     logexport.Rule
	replica  logReplica
	stack    *portainer.Stack
}
type exportStats struct {
	LastActivity                   int64
	Rows, Dropped, Filtered, Bytes int64
	LastPath, Problem              string
}
type exportJob struct {
	exportStats
	ID, State string
}
type runtimeStatus struct {
	Request                          *logexport.RoutingRequest `json:",omitempty"`
	DesiredRevision, AppliedRevision uint64
	Delivery                         string `json:",omitempty"`
	ReviewFrom, ReviewUntil          int64  `json:",omitempty"`
	Managed, PendingStop             bool
	SyncState                        string
	Agent                            bool `json:",omitempty"`
	BufferLimit, BufferBytes         int64
	Suspended                        bool
	S3Ready                          bool
	QueueLimit                       int
	HostReady, VectorRunning         bool
	Readers                          int
	Live                             exportStats
	Job                              exportJob
}
type logRuntime struct {
	supervisor    sync.Mutex
	active        map[string]*logFeed
	workers       atomic.Int64
	resumeAfter   time.Time
	lastHostEvent atomic.Int64
	filters       *logexport.FilterEngine
	elastic       map[portainer.EndpointID]logexport.ElasticTarget
	search        map[portainer.EndpointID]logexport.LokiTarget
	binary        string
	catalog       []logexport.S3Target
	archiveMu     sync.Mutex
	archives      map[string]archiveWorker
	ctx           context.Context
	host          *logexport.Host
	wake          chan struct{}
	slots         chan struct{}
	mu            sync.Mutex
	status        map[string]runtimeStatus
}

func (rt *logRuntime) refresh() {
	select {
	case rt.wake <- struct{}{}:
	default:
	}
}
func (rt *logRuntime) update(id string, update func(*runtimeStatus)) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	s := rt.status[id]
	update(&s)
	rt.status[id] = s
}

// LogTopologyTargets shares the immutable catalogs loaded at startup. The map
// can check approved destination bindings without consulting any external API.
func (h *Handler) LogTopologyTargets() logexport.TopologyTargets {
	if h.exports == nil {
		return logexport.TopologyTargets{}
	}
	return logexport.TopologyTargets{S3: h.exports.catalog, Loki: h.exports.search, Elasticsearch: h.exports.elastic}
}

func (h *Handler) StartLogExports(ctx context.Context) {
	root := os.Getenv("PORTAINER_LOG_EXPORT_ROOT")
	binary := os.Getenv("PORTAINER_VECTOR_BINARY")
	catalog, err := logexport.ParseCatalog(os.Getenv("PORTAINER_LOG_EXPORT_S3_TARGETS"))
	if err != nil {
		log.Warn().Msg("Invalid S3 log export catalog. S3 disabled.")
	}
	search, searchErr := logexport.ParseLoki(os.Getenv("PORTAINER_LOG_EXPORT_LOKI_TARGETS"))
	if searchErr != nil {
		log.Warn().Msg("Invalid Loki catalog. Search disabled.")
	}
	elastic, elasticErr := logexport.ParseElasticsearch(os.Getenv("PORTAINER_LOG_EXPORT_ELASTICSEARCH_TARGETS"))
	if elasticErr != nil {
		log.Warn().Msg("Invalid Elasticsearch log export catalog. Elasticsearch disabled.")
	}
	var host *logexport.Host
	if root != "" {
		host, err = logexport.OpenHost(ctx, root, binary)
		if err != nil {
			log.Warn().Msg("Host log storage unavailable")
		}
	}
	if host == nil && len(catalog) == 0 && len(search) == 0 && len(elastic) == 0 {
		go h.runCollectors(ctx)
		return
	}
	rt := &logRuntime{filters: logexport.NewFilterEngine(ctx, binary), elastic: elastic, search: search, binary: binary, catalog: catalog, archives: make(map[string]archiveWorker), ctx: ctx, host: host, wake: make(chan struct{}, 1), slots: make(chan struct{}, 2), status: map[string]runtimeStatus{}}
	h.exports = rt
	go h.runCollectors(ctx)
	go h.runLogExports(rt)
	if host != nil {
		go h.runRetention(ctx)
	}
}

func (h *Handler) exportTargets(ctx context.Context, ep *portainer.Endpoint, c logexport.Config, manual string) ([]exportTarget, error) {
	return h.exportTargetsWithClient(ctx, nil, ep, c, manual, collectorRegistration{})
}

func (h *Handler) exportTargetsWithClient(ctx context.Context, d *client.Client, ep *portainer.Endpoint, c logexport.Config, manual string, reg collectorRegistration) ([]exportTarget, error) {
	stacks, err := h.DataStore.Stack().ReadAll()
	if err != nil {
		return nil, err
	}
	items, offline := h.logContainersWithClient(ctx, d, ep)
	if offline {
		return nil, errors.New("Docker unavailable")
	}
	sources := logSources(ep.ID, stacks, items, false)
	var out []exportTarget
	for _, rule := range c.Rules {
		var archive *logexport.S3Target
		var search *logexport.LokiTarget
		var elastic *logexport.ElasticTarget
		if c.ElasticRule(rule) {
			if manual != "" {
				continue
			}
			v, ok := reg.ElasticsearchTarget(ep.ID, h.elasticCatalog())
			if !ok || v.Fingerprint() != c.SearchBindings[rule.Definition.DestinationID] {
				continue
			}
			elastic = &v
		} else if c.SearchRule(rule) {
			if manual != "" || h.exports == nil {
				continue
			}
			v, ok := h.exports.search[ep.ID]
			if !ok || v.Fingerprint() != c.SearchBindings[rule.Definition.DestinationID] {
				continue
			}
			search = &v
		} else if !c.HostRule(rule) {
			if h.exports == nil {
				continue
			}
			v, ok := c.S3Target(h.exports.catalog, ep.ID, rule.Definition.DestinationID)
			if !ok {
				continue
			}
			archive = &v
		}
		if manual != "" {
			if rule.ID != manual {
				continue
			}
		} else {
			if rule.EnabledBy == 0 {
				continue
			}
			u, err := h.DataStore.User().Read(rule.EnabledBy)
			if err != nil || u == nil || u.Role != portainer.AdministratorRole {
				continue
			}
		}
		for _, src := range sources {
			if rule.SourceID != src.ID {
				continue
			}
			var stack *portainer.Stack
			if src.StackID != 0 {
				i := slices.IndexFunc(stacks, func(s portainer.Stack) bool { return s.ID == src.StackID })
				if i < 0 {
					continue
				}
				stack = &stacks[i]
			}
			for _, replica := range src.Containers {
				if replica.ID == reg.ContainerID || stack != nil && !composeServiceName.MatchString(replica.Service) {
					continue
				}
				d := rule.Definition
				if !d.IncludesContainer(replica.ID) || d.Service != "" && d.Service != replica.Service {
					continue
				}
				if d.Service == "" && replica.Service != "" && slices.ContainsFunc(c.Rules, func(other logexport.Rule) bool {
					return other.SourceID == rule.SourceID && other.Definition.DestinationID == d.DestinationID && other.Definition.Service == replica.Service && (manual != "" || other.EnabledBy != 0)
				}) {
					continue
				}
				if manual == "" && !slices.ContainsFunc(items, func(v container.Summary) bool { return v.ID == replica.ID && v.State == "running" }) {
					continue
				}
				out = append(out, exportTarget{elastic: elastic, search: search, archive: archive, endpoint: ep, rule: rule, replica: replica, stack: stack})
			}
		}
	}
	return out, nil
}

func (t exportTarget) directory() string {
	if t.archive != nil {
		return t.relative()
	}
	return fmt.Sprintf("env-%d/host-%s/%s", t.endpoint.ID, t.rule.Definition.DestinationID, t.relative())
}
func (t exportTarget) relative() string {
	r := t.rule
	source := "container-" + t.replica.ID
	if t.stack != nil {
		source = fmt.Sprintf("stack-%d", t.stack.ID)
	}
	return fmt.Sprintf("%s/%s/%srule-%s/v%d", source, r.Definition.Path, serviceDir(t.replica.Service), r.ID, r.Version)
}
func serviceDir(name string) string {
	if name == "" {
		return ""
	}
	return name + "/"
}
func (t exportTarget) verify(info container.InspectResponse) bool {
	if info.ContainerJSONBase == nil || info.ID != t.replica.ID || info.Config == nil || info.HostConfig == nil || info.HostConfig.LogConfig.Type == "none" {
		return false
	}
	if strings.Contains(strings.ToLower(info.Config.Image), "portainer/portainer") || strings.Contains(strings.ToLower(info.Config.Image), "portainer/agent") || strings.Contains(strings.ToLower(info.Config.Image), "timberio/vector") || info.Config.Labels["io.portainer.log-export.exclude"] == "true" || len(os.Getenv("HOSTNAME")) >= 12 && strings.HasPrefix(info.ID, os.Getenv("HOSTNAME")) {
		return false
	}
	labels := info.Config.Labels
	if t.stack == nil {
		return t.rule.SourceID == "container/"+info.ID && labels["com.docker.compose.project"] == ""
	}
	service := labels["com.docker.compose.service"]
	if service != t.replica.Service || service == "" || service == "." || service == ".." || strings.ContainsAny(service, "/\\%{}$\x00") || labels["com.docker.compose.project"] != t.stack.Name {
		return false
	}
	services, err := stackconfig.Services(t.stack)
	if err != nil || !slices.Contains(services, service) {
		return false
	}
	// Require the exact managed Compose file in addition to project/service.
	expected := filepath.Clean(filesystem.JoinPaths(t.stack.ProjectPath, t.stack.EntryPoint))
	return filepath.IsAbs(expected) && slices.Contains(strings.Split(labels["com.docker.compose.project.config_files"], ","), expected)
}

func (h *Handler) streamLogs(ctx context.Context, t exportTarget, from, to time.Time, emit func(logexport.Event) error) error {
	return h.streamWhenReady(ctx, t, from, to, nil, emit)
}

func (h *Handler) streamWhenReady(ctx context.Context, t exportTarget, from, to time.Time, ready func() error, emit func(logexport.Event) error) error {
	docker, err := h.DockerClientFactory.CreateClient(t.endpoint, "", nil)
	if err != nil {
		return err
	}
	defer func() { _ = docker.Close() }()
	deadline, cancel := context.WithTimeout(ctx, 5*time.Second)
	info, err := docker.ContainerInspect(deadline, t.replica.ID)
	cancel()
	if err != nil || !t.verify(info) {
		return errors.New("unverified log source")
	}
	d := t.rule.Definition
	if info.Config.Tty && d.Stream != "both" {
		return errors.New("TTY combines stdout and stderr")
	}
	opts := container.LogsOptions{ShowStdout: d.Stream != "stderr", ShowStderr: d.Stream != "stdout", Follow: to.IsZero(), Timestamps: true, Since: from.UTC().Format(time.RFC3339Nano)}
	if !to.IsZero() {
		opts.Until = to.UTC().Format(time.RFC3339Nano)
	}
	rd, err := docker.ContainerLogs(ctx, t.replica.ID, opts)
	if err != nil {
		return err
	}
	defer func() { _ = rd.Close() }()
	if ready != nil {
		if err := ready(); err != nil {
			return err
		}
	}
	meta := t.eventMetadata(info)
	return logexport.ReadLogs(rd, info.Config.Tty, meta, func(e logexport.Event) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if e.Time.Before(from) || !to.IsZero() && !e.Time.Before(to) {
			return nil
		}
		return emit(e)
	})
}

func (h *Handler) desiredReaders(rt *logRuntime) map[string]exportTarget {
	result := map[string]exportTarget{}
	endpoints, err := h.DataStore.Endpoint().Endpoints()
	if err != nil {
		return result
	}
	for i := range endpoints {
		ep := &endpoints[i]
		if ep.Type != portainer.DockerEnvironment || !strings.HasPrefix(ep.URL, "unix://") {
			continue
		}
		registered, err := logexport.HasCollector(h.DataStore, ep.ID)
		if err != nil || registered {
			continue
		}
		c, err := logexport.Read(h.DataStore, ep.ID)
		if err != nil || !slices.ContainsFunc(c.Rules, func(r logexport.Rule) bool { return r.EnabledBy != 0 }) {
			continue
		}
		targets, err := h.exportTargets(rt.ctx, ep, c, "")
		if err != nil {
			continue
		}
		for _, t := range targets {
			if t.elastic != nil {
				continue
			}
			if len(result) >= 32 {
				rt.update(t.rule.ID, func(s *runtimeStatus) { s.Live.Problem = "Reader limit reached" })
				continue
			}
			if t.archive == nil && t.search == nil && !rt.host.Available() {
				continue
			}
			if t.archive != nil || t.search != nil {
				t.writer, err = rt.writer(t)
				if err != nil {
					rt.update(t.rule.ID, func(s *runtimeStatus) {
						s.Live.Problem = "Cannot start writer. Check Vector, buffer configuration and the four-writer limit per destination type."
					})
					continue
				}
			}
			key := feedRouteKey(t)
			result[key] = t
		}
	}
	return result
}

func (t exportTarget) eventMetadata(info container.InspectResponse) logexport.Event {
	meta := logexport.Event{ContainerName: t.replica.Name, ContainerID: t.replica.ID, Service: t.replica.Service, Environment: t.endpoint.Name}
	if t.stack != nil {
		meta.Stack = t.stack.Name
		if t.stack.CurrentDeploymentInfo != nil && info.Config.Labels["org.opencontainers.image.revision"] == t.stack.CurrentDeploymentInfo.ConfigHash {
			meta.Commit = t.stack.CurrentDeploymentInfo.ConfigHash
		}
	}
	return meta
}
