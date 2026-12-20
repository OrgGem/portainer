package stacks

import (
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/docker/docker/api/types/container"
	portainer "github.com/portainer/portainer/api"
	dc "github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/api/stacks/logexport"
	"github.com/stretchr/testify/require"
)

func TestElasticSelectionMembership(t *testing.T) {
	first, second := strings.Repeat("a", 64), strings.Repeat("b", 64)
	stack := logSource{StackID: 1, Containers: []logReplica{{ID: first, Service: "api"}, {ID: second, Service: "db"}}}
	d := logexport.Definition{ContainerIDs: []string{first, second}}
	require.True(t, stack.containsSelection(d))
	d.Service = "api"
	require.False(t, stack.containsSelection(d))
	d.ContainerIDs = []string{first}
	require.True(t, stack.containsSelection(d))
	d.ContainerIDs = []string{first, strings.Repeat("c", 64)}
	require.False(t, stack.containsSelection(d))
	d.Service = ""
	d.ContainerIDs = []string{first}
	require.False(t, logSource{Containers: []logReplica{{ID: first}}}.containsSelection(d))
}

func TestElasticRoutesIgnoreReplacementAndUnselectedReplica(t *testing.T) {
	h, db, stack, ep := managedFixture(t)
	admin := &portainer.User{Username: "operator", Role: portainer.AdministratorRole}
	require.NoError(t, db.User().Create(admin))
	target := logexport.ElasticTarget{EnvironmentID: ep.ID, Name: "Orders", Endpoint: "https://logs.example", IndexPrefix: "orders"}
	reg := collectorRegistration{ContainerID: strings.Repeat("d", 64), ElasticConnection: &target}
	h.DockerClientFactory = dc.NewClientFactory(nil, nil)
	selected := strings.Repeat("a", 64)
	containers := []container.Summary{
		{ID: selected, Names: []string{"/app-web-1"}, State: "running", Labels: map[string]string{"com.docker.compose.project": "app", "com.docker.compose.service": "web"}},
		{ID: strings.Repeat("b", 64), Names: []string{"/app-web-2"}, State: "running", Labels: map[string]string{"com.docker.compose.project": "app", "com.docker.compose.service": "web"}},
	}
	src := logSources(ep.ID, []portainer.Stack{*stack}, containers, false)[0]
	c, err := logexport.Update(db, ep.ID, logexport.Change{Action: "start-search", Kind: logexport.ElasticKind, Actor: admin.ID, SourceID: src.ID, Name: target.Name, Binding: target.Fingerprint(), ApprovedBinding: target.Fingerprint(),
		Definition: logexport.Definition{ContainerIDs: []string{selected}, Service: "web", Parser: "auto"}}, stack.Name, []string{"web"}, true)
	require.NoError(t, err)
	for _, replaced := range []bool{false, true} {
		if replaced {
			containers[0].ID = strings.Repeat("c", 64)
		}
		entries, err := json.Marshal(containers)
		require.NoError(t, err)
		socket := filepath.Join(t.TempDir(), "daemon.sock")
		listener, err := net.Listen("unix", socket)
		require.NoError(t, err)
		ep.URL = "unix://" + socket
		server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("API-Version", "1.45")
			switch {
			case strings.HasSuffix(r.URL.Path, "/_ping"):
				_, _ = w.Write([]byte("OK"))
			case strings.HasSuffix(r.URL.Path, "/containers/json"):
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(entries)
			default:
				t.Errorf("unexpected path %s", r.URL.Path)
				w.WriteHeader(http.StatusBadRequest)
			}
		})}
		go server.Serve(listener)
		routes, err := h.exportTargetsWithClient(t.Context(), nil, ep, c, "", reg)
		require.NoError(t, server.Close())
		require.NoError(t, err)
		env := logDetails{Sources: logSources(ep.ID, []portainer.Stack{*stack}, containers, false), Config: c, Elasticsearch: &logSearchSettings{Name: target.Name, Binding: target.Fingerprint()}}
		row := env.rows()[0]
		if replaced {
			require.Empty(t, routes)
			require.Empty(t, row.Containers)
			require.Equal(t, "No replicas", row.Status)
		} else {
			require.Len(t, routes, 1)
			require.Equal(t, selected, routes[0].replica.ID)
			require.Equal(t, []logReplica{routes[0].replica}, row.Containers)
		}
	}
}
