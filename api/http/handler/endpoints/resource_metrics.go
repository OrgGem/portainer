package endpoints

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sync"
	"time"

	"github.com/gorilla/mux"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/resourcemetrics"
	"github.com/portainer/portainer/api/http/security"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/request"
	"github.com/portainer/portainer/pkg/libhttp/response"
)

type metricsReader struct {
	r      *http.Request
	proxy  http.Handler
	cache  *resourcemetrics.Cache
	key    string
	target string
}

// Bounded recorder avoids returning raw Docker inspect data (Env, labels,
// commands, credentials) or allowing an upstream response to grow indefinitely.
type metricsRecorder struct {
	header   http.Header
	body     bytes.Buffer
	status   int
	overflow bool
}

func (w *metricsRecorder) Header() http.Header { return w.header }
func (w *metricsRecorder) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
func (w *metricsRecorder) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = 200
	}
	if w.body.Len()+len(b) > 8<<20 {
		w.overflow = true
		return 0, errors.New("metrics response too large")
	}
	return w.body.Write(b)
}

type metricsHTTPError struct{ status int }

func (e metricsHTTPError) Error() string {
	return fmt.Sprintf("metrics source returned HTTP %d", e.status)
}

func (m metricsReader) read(path string, target any, ttl time.Duration) (time.Time, error) {
	return m.readCtx(m.r.Context(), path, target, ttl, 15*time.Second)
}

func (m metricsReader) readCtx(waitCtx context.Context, path string, target any, ttl, fetchTimeout time.Duration) (time.Time, error) {
	return m.readWithOpts(waitCtx, path, target, resourcemetrics.GetOptions{TTL: ttl}, fetchTimeout)
}

func (m metricsReader) readWithOpts(waitCtx context.Context, path string, target any, opts resourcemetrics.GetOptions, fetchTimeout time.Duration) (time.Time, error) {
	fetch := func() ([]byte, error) {
		reqCtx := waitCtx
		var cancel context.CancelFunc
		if opts.TTL > 0 {
			reqCtx, cancel = context.WithTimeout(context.WithoutCancel(waitCtx), fetchTimeout)
			defer cancel()
		}
		r := m.r.Clone(reqCtx)
		u, err := url.Parse(path)
		if err != nil {
			return nil, err
		}
		if _, ok := target.(*resourcemetrics.Inspect); ok {
			// The raw body is consumed only by the bounded recorder below.
			r = security.WithMetricsInspect(r)
		}
		r.URL = u
		r.RequestURI = ""
		r.Method = http.MethodGet
		r.Body = nil
		r.ContentLength = 0
		r.Header = make(http.Header)
		if m.target != "" {
			r.Header.Set("X-PortainerAgent-Target", m.target)
		}
		if rc, err := security.RetrieveRestrictedRequestContext(r); err == nil {
			copy := *rc
			r = r.WithContext(security.StoreRestrictedRequestContext(r, &copy))
		}
		w := &metricsRecorder{header: make(http.Header)}
		aborted := false
		func() {
			defer func() {
				if rec := recover(); rec != nil {
					if rec == http.ErrAbortHandler {
						aborted = true
						return
					}
					panic(rec)
				}
			}()
			m.proxy.ServeHTTP(w, r)
		}()
		if w.overflow {
			return nil, errors.New("metrics response too large")
		}
		if aborted {
			return nil, errors.New("metrics upstream aborted")
		}
		if err := reqCtx.Err(); err != nil {
			return nil, err
		}
		// Cache a negative capability probe too, for old or unconfigured Agents.
		if path == "/host/metrics" && (w.status == http.StatusNoContent || w.status == http.StatusNotFound) {
			return []byte("null"), nil
		}
		if w.status != 200 {
			return nil, metricsHTTPError{w.status}
		}
		body := w.body.Bytes()
		if !json.Valid(body) {
			return nil, errors.New("incomplete metrics response")
		}
		return body, nil
	}
	sample, err := m.cache.GetWithOptions(waitCtx, m.key+path, opts, fetch)
	if err != nil {
		return time.Time{}, err
	}
	return sample.At, json.Unmarshal(sample.Data, target)
}

func (h *Handler) metricsReader(r *http.Request) (*portainer.Endpoint, *metricsReader, *httperror.HandlerError) {
	id, err := request.RetrieveNumericRouteVariableValue(r, "id")
	if err != nil {
		return nil, nil, httperror.BadRequest("Invalid environment", err)
	}
	ep, err := h.DataStore.Endpoint().Endpoint(portainer.EndpointID(id))
	if h.DataStore.IsErrObjectNotFound(err) {
		return nil, nil, httperror.NotFound("Environment not found", err)
	}
	if err != nil {
		return nil, nil, httperror.InternalServerError("Unable to read environment", err)
	}
	if err = h.requestBouncer.AuthorizedEndpointOperation(r, ep); err != nil {
		return nil, nil, httperror.Forbidden("Permission denied", err)
	}
	if ep.Type != portainer.DockerEnvironment && ep.Type != portainer.AgentOnDockerEnvironment {
		return nil, nil, httperror.BadRequest("Metrics support Docker Standalone and Docker Agent environments", nil)
	}
	p := h.ProxyManager.GetEndpointProxy(ep)
	if p == nil {
		p, err = h.ProxyManager.CreateAndRegisterEndpointProxy(ep)
		if err != nil {
			return nil, nil, httperror.InternalServerError("Unable to connect metrics source", err)
		}
	}
	token, err := security.RetrieveTokenData(r)
	if err != nil {
		return nil, nil, httperror.Forbidden("Permission denied", err)
	}
	target := ""
	if ep.Type == portainer.AgentOnDockerEnvironment && (len(ep.Snapshots) == 0 || ep.Snapshots[0].Swarm) {
		if rawTarget := r.Header.Get("X-PortainerAgent-Target"); rawTarget != "" {
			if !metricsAgentTarget.MatchString(rawTarget) {
				return nil, nil, httperror.BadRequest("Invalid agent target", nil)
			}
			target = rawTarget
		}
	}
	// User scope also prevents reuse if Docker changes filtering of system/df.
	key := fmt.Sprintf("%d:%s:%d:%s:", ep.ID, ep.URL, token.ID, target)
	return ep, &metricsReader{r: r, proxy: p, cache: h.resourceMetrics, key: key, target: target}, nil
}

func localMetricsRoot(ep *portainer.Endpoint) string {
	endpointURL := os.Getenv("PORTAINER_METRICS_ENDPOINT_URL")
	if endpointURL == "" {
		endpointURL = "unix:///var/run/docker.sock"
	}
	if ep.Type != portainer.DockerEnvironment || ep.URL != endpointURL {
		return ""
	}
	return os.Getenv("PORTAINER_METRICS_HOST_ROOT")
}

var (
	metricsContainerID = regexp.MustCompile(`^[a-f0-9]{12,64}$`)
	metricsAgentTarget = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,128}$`)
)

func (h *Handler) containerMetrics(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	r = r.WithContext(ctx)
	ep, m, herr := h.metricsReader(r)
	if herr != nil {
		return herr
	}
	id := mux.Vars(r)["containerId"]
	if !metricsContainerID.MatchString(id) {
		return httperror.BadRequest("Invalid container ID", nil)
	}
	var inspect resourcemetrics.Inspect
	// Never cache ownership checks. The existing Docker proxy checks resource
	// controls, inherited stack access and current team/role membership here.
	if _, err := m.read("/containers/"+id+"/json", &inspect, 0); err != nil {
		var upstream metricsHTTPError
		if errors.As(err, &upstream) {
			if upstream.status == 403 {
				return httperror.Forbidden("Permission denied", nil)
			}
			if upstream.status == 404 {
				return httperror.NotFound("Container not found", nil)
			}
		}
		return &httperror.HandlerError{StatusCode: http.StatusBadGateway, Message: "Container metrics source unavailable", Err: err}
	}
	var (
		info    resourcemetrics.Info
		infoErr error
		stats   *resourcemetrics.Stats
		disk    resourcemetrics.DiskUsage
		diskAt  time.Time
		diskErr error
		wg      sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, infoErr = m.read("/info", &info, 30*time.Second)
	}()
	go func() {
		defer wg.Done()
		// Bound caller wait for slow /system/df scans to 2.5s while using a dedicated
		// slow semaphore + stale-while-revalidate + 60s failure cooldown.
		diskCtx, diskCancel := context.WithTimeout(ctx, 2500*time.Millisecond)
		defer diskCancel()
		diskAt, diskErr = m.readWithOpts(diskCtx, "/system/df?type=container&type=volume", &disk, resourcemetrics.GetOptions{
			TTL:      60 * time.Second,
			StaleTTL: 5 * time.Minute,
			NegTTL:   60 * time.Second,
			Slow:     true,
		}, 45*time.Second)
	}()
	if inspect.State.Running {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var sample resourcemetrics.Stats
			if _, err := m.read("/containers/"+inspect.ID+"/stats?stream=false", &sample, 30*time.Second); err == nil {
				stats = &sample
			}
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, context.DeadlineExceeded) {
			status = http.StatusGatewayTimeout
		}
		return &httperror.HandlerError{StatusCode: status, Message: "Container metrics timed out", Err: err}
	}
	if infoErr != nil && diskErr != nil && (!inspect.State.Running || stats == nil) {
		return &httperror.HandlerError{StatusCode: http.StatusBadGateway, Message: "Container metrics source unavailable", Err: infoErr}
	}
	u := resourcemetrics.Container(inspect, info, stats, nil)
	if diskErr == nil {
		u = resourcemetrics.Container(inspect, info, stats, &disk)
		u.StorageSampledAt = &diskAt
	} else {
		u.Notes = append(u.Notes, "Storage data unavailable")
	}
	if infoErr != nil {
		u.Notes = append(u.Notes, "Host capacity unavailable")
	}
	if inspect.State.Running && stats == nil {
		u.Notes = append(u.Notes, "Live container statistics unavailable")
	}
	if root := localMetricsRoot(ep); root != "" && len(inspect.Mounts) > 0 {
		sources := make([]string, len(inspect.Mounts))
		for i, mount := range inspect.Mounts {
			sources[i] = mount.Source
		}
		fsMetrics := resourcemetrics.HostFilesystems(ctx, root, sources)
		for i := range inspect.Mounts {
			u.Mounts[i].Filesystem = fsMetrics[i]
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	return response.JSON(w, u)
}

// @id EndpointMetrics
// @summary Get Docker host resource usage
// @description Return CPU, memory and filesystem usage for a Docker Standalone environment.
// @description Missing counters are null. Older Agents may omit page size and memory pressure counters.
// @description **Access policy**: restricted
// @tags endpoints
// @security ApiKeyAuth
// @security jwt
// @produce json
// @param id path int true "Environment identifier"
// @param X-PortainerAgent-Target header string false "Target node for an Agent connection"
// @success 200 {object} resourcemetrics.Usage "Host resource usage and capacity"
// @failure 400 "Invalid environment or Agent target"
// @failure 403 "Access denied"
// @failure 404 "Environment not found"
// @failure 500 "Server error"
// @failure 502 "Docker metrics source unavailable"
// @router /endpoints/{id}/metrics [get]
func (h *Handler) endpointMetrics(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	r = r.WithContext(ctx)
	ep, m, herr := h.metricsReader(r)
	if herr != nil {
		return herr
	}
	var info resourcemetrics.Info
	at, err := m.read("/info", &info, 30*time.Second)
	if err != nil {
		return &httperror.HandlerError{StatusCode: http.StatusBadGateway, Message: "Environment metrics source unavailable", Err: err}
	}
	u := resourcemetrics.Usage{SampledAt: at, CPU: resourcemetrics.Unknown("cores", "host capacity; usage unavailable"), Memory: resourcemetrics.Unknown("bytes", "host capacity; usage unavailable"), State: "host", Source: "Docker Engine capacity", Mounts: []resourcemetrics.Mount{}, Notes: []string{}}
	if info.NCPU > 0 {
		u.CPU.Total = resourcemetrics.Number(float64(info.NCPU))
	}
	if info.MemTotal > 0 {
		u.Memory.Total = resourcemetrics.Number(float64(info.MemTotal))
	}
	if root := localMetricsRoot(ep); root != "" && info.OSType == "linux" {
		if sample, err := h.localHostSample(ctx, root, info); err == nil {
			u = sample
		}
	} else {
		u.Notes = append(u.Notes, "Host usage requires a read-only Linux host metrics mount")
		if ep.Type == portainer.AgentOnDockerEnvironment {
			var agent struct {
				Version int
				Host    resourcemetrics.Usage
			}
			if _, err := m.read("/host/metrics", &agent, 30*time.Second); err == nil && agent.Version == 1 && agent.Host.State == "host" && !agent.Host.SampledAt.IsZero() && (agent.Host.CPU.Used != nil || agent.Host.Memory.Used != nil) {
				w.Header().Set("Cache-Control", "no-store")
				return response.JSON(w, agent.Host)
			}
			u.Notes = []string{"Agent host metrics unavailable. Check the Agent version and read-only host mount."}
			var storage struct {
				RootDir   string `json:"rootDir"`
				Total     uint64 `json:"totalBytes"`
				Available uint64 `json:"availableBytes"`
			}
			if at, err := m.read("/host/docker-storage", &storage, 60*time.Second); err == nil && storage.Total > 0 && storage.Total >= storage.Available {
				u.StorageSampledAt = &at
				u.Mounts = append(u.Mounts, resourcemetrics.Mount{Target: storage.RootDir, Type: "Docker data filesystem", Data: resourcemetrics.Metric{Used: resourcemetrics.Number(float64(storage.Total - storage.Available)), Total: resourcemetrics.Number(float64(storage.Total)), Unit: "bytes", Basis: "shared filesystem; used includes reserved blocks (Agent source)"}})
			}
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	return response.JSON(w, u)
}
