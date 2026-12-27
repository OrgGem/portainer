package containers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/datastore"
	"github.com/portainer/portainer/api/docker"
	dockerclient "github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/api/http/middlewares"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/internal/authorization"
	"github.com/portainer/portainer/api/internal/testhelpers"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/require"
)

const (
	recreateOldContainerID = "1111111111111111111111111111111111111111111111111111111111111111"
	recreateNewContainerID = "2222222222222222222222222222222222222222222222222222222222222222"
	recreateContainerName  = "target"
	recreateOwnerID        = portainer.UserID(2)
	recreateOtherUserID    = portainer.UserID(3)
)

type recreateFault struct {
	deferred     *linkRetryFixture
	finalInspect int
	stopCleanup  bool
	lostStart    bool
}

// fakeRecreateDaemon answers the Docker calls a recreate makes for a container with no
// networks: inspect (old and new container), stop, rename, create, start and remove. When
// inspectStatus is not 200, every inspect fails with that status. Stop, rename and remove by
// container name fail, so a recreate must act on the resolved container ID.
func fakeRecreateDaemon(t *testing.T, inspectStatus int, fault recreateFault) string {
	t.Helper()

	var stopped, removedAttempt atomic.Bool
	var marker atomic.Value
	container := func(id string) map[string]any {
		return map[string]any{
			"Id":              id,
			"Name":            "/" + recreateContainerName,
			"Config":          map[string]any{"Image": "nginx:latest", "Labels": map[string]string{}},
			"HostConfig":      map[string]any{},
			"NetworkSettings": map[string]any{"Networks": map[string]any{}},
			"State":           map[string]any{"Running": id != recreateOldContainerID || !stopped.Load()},
		}
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fail := func(status int) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "simulated Docker error"})
		}
		switch {
		case fault.lostStart && strings.HasSuffix(r.URL.Path, "/containers/"+recreateNewContainerID+"/start"):
			fail(http.StatusGatewayTimeout)
		case fault.deferred != nil && removedAttempt.Load() && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/json"):
			retry := fault.deferred
			if !retry.ready.Load() {
				fail(503)
				return
			}
			id := path.Base(strings.TrimSuffix(r.URL.Path, "/json"))
			data := container(id)
			if id == recreateOldContainerID {
				data["Name"] = "/" + recreateContainerName + "-old"
				data["State"] = map[string]any{"Running": retry.oldRunning, "Status": "exited"}
			} else {
				label := marker.Load().(string)
				if retry.wrongMarker {
					label = "other-recreate"
				}
				data["Config"] = map[string]any{"Labels": map[string]string{"io.portainer.recreate.id": label}}
			}
			_ = json.NewEncoder(w).Encode(data)
			retry.reads.Add(1)
		case fault.stopCleanup && r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/containers/"+recreateOldContainerID):
			removedAttempt.Store(true)
			fail(http.StatusConflict)
		case fault.finalInspect != 0 && strings.HasSuffix(r.URL.Path, "/containers/"+recreateNewContainerID+"/json"):
			fail(fault.finalInspect)
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("Api-Version", "1.41")
			w.Header().Set("Ostype", "linux")
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/json"):
			if inspectStatus != http.StatusOK {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(inspectStatus)
				_ = json.NewEncoder(w).Encode(map[string]string{"message": "inspect failed"})

				return
			}

			id := recreateOldContainerID
			if path.Base(strings.TrimSuffix(r.URL.Path, "/json")) == recreateNewContainerID {
				id = recreateNewContainerID
			}

			_ = json.NewEncoder(w).Encode(container(id))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/containers/create"):
			if fault.deferred != nil {
				var payload struct{ Labels map[string]string }
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Error(err)
				}
				marker.Store(payload.Labels["io.portainer.recreate.id"])
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"Id": recreateNewContainerID, "Warnings": []string{}})
		case (r.Method == http.MethodPost || r.Method == http.MethodDelete) && strings.Contains(r.URL.Path, "/"+recreateContainerName+"/"):
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/containers/"+recreateOldContainerID+"/stop"):
			stopped.Store(true)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost, r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	return "tcp://" + strings.TrimPrefix(srv.URL, "http://")
}

// newRecreateRouter serves POST /{id}/containers/{containerId}/recreate through the real
// endpoint middleware and handler.recreate, as the given user. The owner holds a private
// resource control and a webhook on the old container.
func newRecreateRouter(t *testing.T, inspectStatus int, userID portainer.UserID) (http.Handler, *datastore.Store) {
	t.Helper()

	return recreateRouterWithFault(t, inspectStatus, userID, recreateFault{})
}

func recreateRouterWithFault(t *testing.T, inspectStatus int, userID portainer.UserID, fault recreateFault) (http.Handler, *datastore.Store) {
	t.Helper()
	_, store := datastore.MustNewTestStore(t, true, false)

	require.NoError(t, store.Endpoint().Create(&portainer.Endpoint{ID: 1, Type: portainer.DockerEnvironment, URL: fakeRecreateDaemon(t, inspectStatus, fault)}))
	require.NoError(t, store.ResourceControl().Create(authorization.NewPrivateResourceControl(recreateOldContainerID, portainer.ContainerResourceControl, recreateOwnerID)))
	require.NoError(t, store.Webhook().Create(&portainer.Webhook{ID: 1, Token: "token", ResourceID: recreateOldContainerID, EndpointID: 1}))

	factory := dockerclient.NewClientFactory(nil, nil)
	handler := NewHandler("/containers", testhelpers.NewTestRequestBouncer(), store, factory, docker.NewContainerService(factory, store))

	asUser := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(security.StoreRestrictedRequestContext(r, &security.RestrictedRequestContext{
				UserID: userID,
				User:   &portainer.User{ID: userID, Role: portainer.StandardUserRole},
			})))
		})
	}

	router := mux.NewRouter()
	router.Handle("/{id}/containers/{containerId}/recreate",
		middlewares.WithEndpoint(store.Endpoint(), "id")(asUser(httperror.LoggerHandler(handler.recreate)))).Methods(http.MethodPost)

	return router, store
}

func serveRecreate(router http.Handler, containerRef, body string) *httptest.ResponseRecorder {
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/1/containers/"+containerRef+"/recreate", strings.NewReader(body)))

	return rr
}

// TestRecreate_Owner_ByName_MovesResourceControlAndWebhook covers the full success path:
// the owner recreates by name, and the resource control and webhook follow the new container.
func TestRecreate_Owner_ByName_MovesResourceControlAndWebhook(t *testing.T) {
	t.Parallel()

	router, store := newRecreateRouter(t, http.StatusOK, recreateOwnerID)

	rr := serveRecreate(router, recreateContainerName, `{"PullImage": false}`)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	rc, err := store.ResourceControl().ResourceControlByResourceIDAndType(recreateNewContainerID, portainer.ContainerResourceControl)
	require.NoError(t, err)
	require.NotNil(t, rc)
	require.True(t, authorization.UserCanAccessResource(recreateOwnerID, nil, rc))

	webhook, err := store.Webhook().WebhookByResourceID(recreateNewContainerID)
	require.NoError(t, err)
	require.Equal(t, portainer.WebhookID(1), webhook.ID)
}

func TestRecreate_NonOwner_Forbidden(t *testing.T) {
	t.Parallel()

	router, store := newRecreateRouter(t, http.StatusOK, recreateOtherUserID)

	rr := serveRecreate(router, recreateOldContainerID, `{}`)
	require.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())

	webhook, err := store.Webhook().WebhookByResourceID(recreateOldContainerID)
	require.NoError(t, err)
	require.Equal(t, portainer.WebhookID(1), webhook.ID)
}

func TestRecreate_InspectStatus(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name          string
		inspectStatus int
		want          int
	}{
		{name: "missing container is 404", inspectStatus: http.StatusNotFound, want: http.StatusNotFound},
		{name: "daemon error is 500", inspectStatus: http.StatusInternalServerError, want: http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			router, _ := newRecreateRouter(t, tc.inspectStatus, recreateOwnerID)

			rr := serveRecreate(router, recreateOldContainerID, `{}`)
			require.Equal(t, tc.want, rr.Code, rr.Body.String())
		})
	}
}

func TestRecreate_InvalidPayload(t *testing.T) {
	t.Parallel()

	router, _ := newRecreateRouter(t, http.StatusOK, recreateOwnerID)

	rr := serveRecreate(router, recreateOldContainerID, `not json`)
	require.Equal(t, http.StatusBadRequest, rr.Code, rr.Body.String())
}

func TestRecreateHandoff(t *testing.T) {
	for _, tc := range []struct {
		name     string
		fault    recreateFault
		wantHTTP int
		moved    bool
	}{
		{"cleanup incomplete", recreateFault{stopCleanup: true}, 200, true},
		{"final inspect offline", recreateFault{finalInspect: 503}, 500, true},
		{"cleanup and final inspect offline", recreateFault{stopCleanup: true, finalInspect: 503}, 500, true},
		{"replacement missing", recreateFault{finalInspect: 404}, 500, false},
		{"start unconfirmed", recreateFault{lostStart: true, finalInspect: 503}, 500, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router, store := recreateRouterWithFault(t, 200, recreateOwnerID, tc.fault)
			rr := serveRecreate(router, recreateOldContainerID, "{}")
			require.Equal(t, tc.wantHTTP, rr.Code, rr.Body.String())
			id := recreateOldContainerID
			if tc.moved {
				id = recreateNewContainerID
				if tc.wantHTTP == 500 {
					require.Contains(t, rr.Body.String(), "Replacement started and linked")
				}
			}
			wh, err := store.Webhook().WebhookByResourceID(id)
			require.NoError(t, err)
			require.Equal(t, id, wh.ResourceID)
			rc, err := store.ResourceControl().ResourceControlByResourceIDAndType(id, portainer.ContainerResourceControl)
			require.NoError(t, err)
			require.NotNil(t, rc)
			require.True(t, authorization.UserCanAccessResource(recreateOwnerID, nil, rc))
			dst, err := store.ResourceControl().ResourceControlByResourceIDAndType(recreateNewContainerID, portainer.ContainerResourceControl)
			require.NoError(t, err)
			require.Equal(t, tc.moved, dst != nil)
		})
	}
}

func TestRecreateHandoffAtomicAndIdempotent(t *testing.T) {
	_, store := datastore.MustNewTestStore(t, true, false)
	require.NoError(t, store.ResourceControl().Create(authorization.NewPrivateResourceControl("old", portainer.ContainerResourceControl, recreateOwnerID)))
	create := func(ep portainer.EndpointID, id string) *portainer.Webhook {
		h := &portainer.Webhook{EndpointID: ep, ResourceID: id}
		require.NoError(t, store.Webhook().Create(h))
		return h
	}
	src, other, duplicate := create(1, "old"), create(2, "old"), create(1, "new")
	transfer := func() error { return docker.TransferRecreatedContainer(store.Connection(), 1, "old", "new") }
	require.ErrorContains(t, transfer(), "both container IDs")
	ctrls, err := store.ResourceControl().ReadAll()
	require.NoError(t, err)
	require.Len(t, ctrls, 1, "a webhook conflict must roll back the linked control")
	require.NoError(t, store.Webhook().Delete(duplicate.ID))
	require.NoError(t, transfer())
	require.NoError(t, transfer())
	moved, err := store.Webhook().Read(src.ID)
	require.NoError(t, err)
	require.Equal(t, "new", moved.ResourceID)
	alias, err := store.Webhook().Read(other.ID)
	require.NoError(t, err)
	require.Equal(t, "old", alias.ResourceID)
	ctrls, err = store.ResourceControl().ReadAll()
	require.NoError(t, err)
	require.Len(t, ctrls, 2)
}

func TestRecreateHandoffPreservesParentControl(t *testing.T) {
	_, store := datastore.MustNewTestStore(t, true, false)
	parent := authorization.NewPrivateResourceControl("stack", portainer.StackResourceControl, recreateOwnerID)
	parent.SubResourceIDs = []string{"old", "other"}
	require.NoError(t, store.ResourceControl().Create(parent))
	for range 2 {
		require.NoError(t, docker.TransferRecreatedContainer(store.Connection(), 1, "old", "new"))
	}
	controls, err := store.ResourceControl().ReadAll()
	require.NoError(t, err)
	require.Len(t, controls, 1)
	require.Equal(t, "stack", controls[0].ResourceID)
	require.ElementsMatch(t, []string{"old", "other", "new"}, controls[0].SubResourceIDs)
}

type linkRetryFixture struct {
	ready                   atomic.Bool
	reads                   atomic.Int32
	oldRunning, wrongMarker bool
}

// The first server instance loses Inspect of the original after Start and
// Remove. A new instance has only the datastore, with no active policy.
func TestRecreateLinksAfterServerRestart(t *testing.T) {
	for _, tc := range []struct {
		name                                 string
		running, wrongMarker, missingNetwork bool
	}{
		{name: "stopped predecessor"},
		{name: "both active", running: true},
		{name: "wrong operation", wrongMarker: true},
		{name: "missing attachment", missingNetwork: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			probe := &linkRetryFixture{oldRunning: tc.running, wrongMarker: tc.wrongMarker}
			router, store := recreateRouterWithFault(t, 200, recreateOwnerID, recreateFault{stopCleanup: true, deferred: probe})
			rr := serveRecreate(router, recreateOldContainerID, "{}")
			require.Equal(t, 500, rr.Code)
			require.Contains(t, rr.Body.String(), "previous container stayed stopped")
			wh, err := store.Webhook().WebhookByResourceID(recreateOldContainerID)
			require.NoError(t, err)
			require.Equal(t, recreateOldContainerID, wh.ResourceID)
			if tc.missingNetwork {
				// A newer receipt includes the original network identity. The
				// replacement returned by this daemon has no attachments.
				key := []byte("docker-recreate-links-v1")
				var receipts []map[string]any
				require.NoError(t, store.Connection().GetObject("settings", key, &receipts))
				require.Len(t, receipts, 1)
				receipts[0]["OriginalNetworks"] = `{"backend":"network-id"}`
				require.NoError(t, store.Connection().UpdateObject("settings", key, receipts))
			}
			probe.ready.Store(true)
			svc := docker.NewContainerService(dockerclient.NewClientFactory(nil, nil), store)
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			go func() { defer close(done); svc.RunRecreateHandoffs(ctx) }()
			defer func() { cancel(); <-done }()
			want := recreateNewContainerID
			if tc.running || tc.wrongMarker || tc.missingNetwork {
				want = recreateOldContainerID
			}
			require.Eventually(t, func() bool {
				if probe.reads.Load() < 1 || !tc.wrongMarker && !tc.missingNetwork && probe.reads.Load() < 2 {
					return false
				}
				hook, err := store.Webhook().WebhookByResourceID(want)
				return err == nil && hook != nil && hook.ResourceID == want
			}, 5*time.Second, 10*time.Millisecond)
			cancel()
			<-done
			control, err := store.ResourceControl().ResourceControlByResourceIDAndType(recreateNewContainerID, portainer.ContainerResourceControl)
			require.NoError(t, err)
			require.Equal(t, want == recreateNewContainerID, control != nil)
			var pending []any
			require.NoError(t, store.Connection().GetObject("settings", []byte("docker-recreate-links-v1"), &pending))
			require.Equal(t, want == recreateOldContainerID, len(pending) == 1)
		})
	}
}
