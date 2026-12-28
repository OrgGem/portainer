package docker

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/internal/testhelpers"
	"github.com/portainer/portainer/pkg/authorization"

	"github.com/docker/docker/api/types/system"
	"github.com/stretchr/testify/require"
)

// The logs API reads the logs itself, so it has to apply the same custom role
// rules as the Docker proxy does.
func TestContainerLogsFollowCustomRole(t *testing.T) {
	granted, other, socket := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	mounts := map[string]string{socket: `[{"Type":"bind","Source":"/var/run/docker.sock","Destination":"/var/run/docker.sock"}]`}
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(r.URL.Path, "/")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("Api-Version", "1.41")
		case strings.HasSuffix(r.URL.Path, "/info"):
			_, _ = w.Write([]byte(`{"ID":"docker","OSType":"linux"}`))
		case strings.HasSuffix(r.URL.Path, "/json"):
			id := parts[len(parts)-2]
			mount := mounts[id]
			if mount == "" {
				mount = "[]"
			}
			_, _ = fmt.Fprintf(w, `{"Id":"%s","Config":{"Labels":{}},"HostConfig":{},"Mounts":%s}`, id, mount)
		case strings.HasSuffix(r.URL.Path, "/logs"):
			// An empty log.
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(daemon.Close)

	handler, jwtService, store := newDashboardAuthTestHandler(t)
	endpoint, err := store.Endpoint().Endpoint(1)
	require.NoError(t, err)
	endpoint.URL = "tcp://" + strings.TrimPrefix(daemon.URL, "http://")
	endpoint.GroupID = 1
	require.NoError(t, store.Endpoint().UpdateEndpoint(1, endpoint))
	require.NoError(t, store.Snapshot().Create(&portainer.Snapshot{EndpointID: 1, Docker: &portainer.DockerSnapshot{
		SnapshotRaw: portainer.DockerSnapshotRaw{Info: system.Info{ID: "docker", OSType: "linux"}},
	}}))
	user := &portainer.User{Username: "member", Role: portainer.StandardUserRole}
	require.NoError(t, store.User().Create(user))
	require.NoError(t, store.TeamMembership().Create(&portainer.TeamMembership{UserID: user.ID, TeamID: 4}))

	revision := 0
	apply := func(permissions string) {
		t.Helper()
		revision++
		role := portainer.AccessRole{ID: 3, Name: "role", Enabled: true, Scope: "selected", Permissions: strings.Fields(permissions), Resources: []portainer.AccessResource{
			{Kind: "container", ID: granted}, {Kind: "container", ID: socket},
		}}
		domain := &portainer.AccessDomain{ID: 1, Endpoints: []portainer.EndpointID{1}, DaemonID: "docker", Mode: "enforced", Assignments: map[portainer.TeamID]int{4: 3}, Roles: []portainer.AccessRole{role}}
		require.NoError(t, store.UpdateTx(func(tx dataservices.DataStoreTx) error {
			return authorization.SaveAccessState(tx, &portainer.AccessState{Revision: revision, Domains: map[portainer.EndpointID]*portainer.AccessDomain{1: domain}})
		}))
	}
	status := func(container string) int {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/docker/1/containers/"+container+"/logs", nil)
		tk, _, err := jwtService.GenerateToken(&portainer.TokenData{ID: user.ID, Username: user.Username, Role: user.Role})
		require.NoError(t, err)
		testhelpers.AddTestSecurityCookie(req, tk)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		return rr.Code
	}

	apply("environment.view containers.view containers.logs")
	require.Equal(t, http.StatusOK, status(granted))
	require.Equal(t, http.StatusForbidden, status(other))
	require.Equal(t, http.StatusForbidden, status(socket))

	// Inspecting a container does not include reading its logs.
	apply("environment.view containers.view containers.inspect")
	require.Equal(t, http.StatusForbidden, status(granted))
}
