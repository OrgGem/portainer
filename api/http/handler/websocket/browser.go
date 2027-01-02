package websocket

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
	"github.com/gorilla/websocket"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/audit"
	"github.com/portainer/portainer/api/audit/trace"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/logoutcontext"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
)

var (
	browserID    = regexp.MustCompile(`^[a-f0-9]{64}$`)
	browserPath  = regexp.MustCompile(`^/[a-zA-Z0-9._~/-]{0,511}$`)
	browserUsers sync.Map
)

type browserRequest struct {
	endpointID portainer.EndpointID
	target     string
	url        string
}

// Keep the server-side image and limits together for the entire session.
// They must never be supplied through the WebSocket query string.
type browserLaunch struct {
	browserRequest
	image    string
	settings portainer.BrowserWorkerSettings
}

func (b browserLaunch) lifetime() time.Duration {
	return time.Duration(b.settings.SessionTimeoutMinutes) * time.Minute
}

// Only the initial loopback URL is configurable. A shared network namespace
// also exposes the target's other routes, so this feature is admin-only.
func parseBrowserRequest(raw string) (browserRequest, error) {
	var b browserRequest
	invalid := errors.New("invalid browser destination")
	q, err := url.ParseQuery(raw)
	if err != nil {
		return b, invalid
	}
	for k, values := range q {
		switch k {
		case "endpointId", "id", "port", "protocol", "path":
			if len(values) != 1 {
				return b, invalid
			}
		default:
			return b, invalid
		}
	}
	id, err := strconv.ParseUint(q.Get("endpointId"), 10, 31)
	if err != nil || id == 0 || !browserID.MatchString(q.Get("id")) {
		return b, invalid
	}
	port, err := strconv.ParseUint(q.Get("port"), 10, 16)
	if err != nil || port == 0 {
		return b, invalid
	}
	protocol, path := q.Get("protocol"), q.Get("path")
	if path == "" {
		path = "/"
	}
	if (protocol != "http" && protocol != "https") || !browserPath.MatchString(path) || strings.HasPrefix(path, "//") {
		return b, invalid
	}
	b.endpointID, b.target = portainer.EndpointID(id), q.Get("id")
	b.url = fmt.Sprintf("%s://127.0.0.1:%d%s", protocol, port, path)
	return b, nil
}

// Reject missing and foreign origins before opening a cookie-authenticated
// WebSocket. Gorilla also checks the handshake against the request Host.
func sameBrowserOrigin(r *http.Request) bool {
	if len(r.Header.Values("Origin")) != 1 {
		return false
	}
	u, err := url.Parse(r.Header.Get("Origin"))
	return err == nil && (u.Scheme == "https" || (u.Scheme == "http" && r.TLS == nil)) &&
		u.Host != "" && strings.EqualFold(u.Host, r.Host) && u.User == nil && u.Path == "" && u.RawQuery == "" && u.Fragment == ""
}

// websocketBrowser binds one disposable worker to exactly one authenticated
// WebSocket. Closing the tab ends the session, with no reconnect token.
func (h *Handler) websocketBrowser(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	token, err := security.RetrieveTokenData(r)
	if err != nil || token.Role != portainer.AdministratorRole || !sameBrowserOrigin(r) {
		return httperror.Forbidden("Only Portainer administrators can open remote browsers", err)
	}
	settings, err := h.DataStore.Settings().Settings()
	if err != nil {
		return httperror.InternalServerError("Unable to read the remote browser settings", err)
	}
	image := settings.EffectiveRemoteBrowserImage()
	if image == "" {
		return httperror.NotFound("Remote browser is disabled", nil)
	}
	req, err := parseBrowserRequest(r.URL.RawQuery)
	if err != nil {
		return httperror.BadRequest("Invalid browser destination", err)
	}
	launch := browserLaunch{browserRequest: req, image: image, settings: settings.EffectiveRemoteBrowserWorker()}
	if err := launch.settings.Validate(); err != nil {
		return httperror.InternalServerError("Invalid browser worker settings", err)
	}
	ep, err := h.DataStore.Endpoint().Endpoint(req.endpointID)
	if err != nil {
		return httperror.NotFound("Environment unavailable", err)
	}
	if err := h.requestBouncer.AuthorizedEndpointOperation(r, ep); err != nil {
		return httperror.Forbidden("Environment access denied", err)
	}
	if !runtimepolicy.Eligible(ep) || (ep.Type == portainer.DockerEnvironment && !strings.HasPrefix(ep.URL, "unix://")) {
		return httperror.BadRequest("Select Docker Local or a Docker Agent", nil)
	}
	trace.Enrich(r.Context(), func(e *audit.Event) {
		e.EnvironmentID = int(ep.ID)
		e.TargetID = req.target
		e.ContainerID = req.target
	})
	conn, err := h.connectionUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return nil // Upgrade wrote the error.
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(r.Context(), launch.lifetime())
	defer cancel()
	if token.Token != "" {
		stop := context.AfterFunc(logoutcontext.GetContext(token.Token), cancel)
		defer stop()
	}
	code, reason := websocket.CloseNormalClosure, "Session ended"
	if err := h.serveBrowser(ctx, conn, r, ep, token.ID, launch); err != nil {
		code, reason = websocket.CloseInternalServerErr, err.Error()
		trace.Enrich(r.Context(), func(e *audit.Event) { e.Result = "failed" })
	}
	_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason), time.Now().Add(time.Second))
	return nil
}

func (h *Handler) serveBrowser(ctx context.Context, conn *websocket.Conn, r *http.Request, ep *portainer.Endpoint, user portainer.UserID, launch browserLaunch) error {
	validSession := func() bool {
		session, err := h.requestBouncer.CookieAuthLookup(r)
		if err != nil || session == nil || session.ID != user || session.Role != portainer.AdministratorRole {
			return false
		}
		current, err := h.DataStore.User().Read(user)
		if err != nil || current.Role != portainer.AdministratorRole {
			return false
		}
		live, err := h.DataStore.Endpoint().Endpoint(ep.ID)
		return err == nil && live.URL == ep.URL && live.Type == ep.Type
	}
	if !validSession() {
		return errors.New("Sign in to Portainer as an administrator.")
	}
	if _, busy := browserUsers.LoadOrStore(user, struct{}{}); busy {
		return errors.New("You already have a browser session open.")
	}
	defer browserUsers.Delete(user)

	cli, err := h.DockerClientFactory.CreateClient(ep, "", nil)
	if err != nil {
		return errors.New("Cannot connect to Docker.")
	}
	defer cli.Close()
	start, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	worker, err := h.startBrowser(start, cli, ep, launch)
	if err != nil {
		return err
	}
	defer worker.remove(cli)
	if !validSession() || !h.browserTargetAlive(start, cli, ep.ID, launch.target, worker.startedAt) {
		return errors.New("Target or access changed during browser startup.")
	}
	exec, err := cli.ContainerExecCreate(start, worker.id, container.ExecOptions{
		User: browserUser, Cmd: []string{"/bin/sh", "-c", stockBridge}, AttachStdin: true, AttachStdout: true,
	})
	if err != nil {
		return errors.New("Could not start the browser bridge.")
	}
	stream, err := h.DockerClientFactory.OpenExecStream(ctx, ep, cli, exec.ID)
	if err != nil {
		return errors.New("Could not open the browser stream. Check the companion Agent version.")
	}
	return proxyBrowser(ctx, conn, newWithoutH264(stream), func(check context.Context) error {
		if !validSession() || !h.browserTargetAlive(check, cli, ep.ID, launch.target, worker.startedAt) {
			return errors.New("The target or administrator session is no longer available.")
		}
		if !h.browserMemoryAvailable(check, ep, 0) {
			return errors.New("Session ended to protect host memory. Check available RAM and host metrics.")
		}
		return nil
	})
}

func (h *Handler) browserTargetAlive(ctx context.Context, cli *client.Client, ep portainer.EndpointID, id, startedAt string) bool {
	target, err := cli.ContainerInspect(ctx, id)
	if err != nil || !browserTargetAllowed(target, id) || target.State.StartedAt != startedAt {
		return false
	}
	reg, err := security.ReadExternalCollectorResources(h.DataStore.Connection(), ep)
	return err == nil && reg.ContainerID != id && !reg.ProtectsContainer(id, target.Mounts)
}
