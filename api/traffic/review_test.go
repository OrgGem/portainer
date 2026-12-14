package traffic

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/docker/docker/client"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/datastore"
	"github.com/portainer/portainer/api/stacks/stackutils"
	"github.com/portainer/portainer/api/traffic/protocol"
	"github.com/portainer/portainer/pkg/authorization"
	"github.com/stretchr/testify/require"
)

func TestReviewRequiresCurrentStackAndPermissions(t *testing.T) {
	_, ds := datastore.MustNewTestStore(t, true, false)
	user := &portainer.User{Username: "author", ID: 11, Role: portainer.StandardUserRole}
	require.NoError(t, ds.User().Create(user))
	ep := &portainer.Endpoint{ID: 1, Type: portainer.DockerEnvironment, URL: "unix:///var/run/docker.sock", UserAccessPolicies: portainer.UserAccessPolicies{user.ID: {}}}
	ep.SecuritySettings.AllowStackManagementForRegularUsers = true
	require.NoError(t, ds.Endpoint().Create(ep))
	stack := &portainer.Stack{ID: 7, Name: "shop", EndpointID: ep.ID, Type: portainer.DockerComposeStack, CreationDate: 111, Status: portainer.StackStatusActive, ProjectPath: t.TempDir(), EntryPoint: "compose.yml", CurrentDeploymentInfo: &portainer.StackDeploymentInfo{ConfigHash: "first"}}
	require.NoError(t, os.WriteFile(filepath.Join(stack.ProjectPath, stack.EntryPoint), []byte("services:\n  web:\n    image: nginx\n"), 0600))
	require.NoError(t, ds.Stack().Create(stack))
	e := engine{ep: ep, ds: ds}
	state := State{HostID: "engine-A", Pair: Pair{Token: "private"}, Applied: Revision{Number: 5, Routes: []Route{{Host: "hidden.test", Path: "/", Source: "8/1/db", Port: 80, Balance: "roundrobin", Timeout: 10, Window: 1}}}}
	require.NoError(t, e.store(&state, false))
	change := &Suggestion{Host: "shop.test", Path: "/", Service: "web", Port: 8080}
	submit := func() (ProposalForm, error) { return Propose(ds, ep, stack.ID, user.ID, change) }
	_, err := submit()
	require.Error(t, err, "environment membership alone cannot propose")
	rc := authorization.NewPrivateResourceControl(stackutils.ResourceControlID(ep.ID, stack.Name), portainer.StackResourceControl, user.ID)
	require.NoError(t, ds.ResourceControl().Create(rc))
	change.Service = "db"
	_, err = submit()
	require.Error(t, err)
	change.Service = "web"
	form, err := submit()
	require.NoError(t, err)
	require.Len(t, form.Pending, 1)
	body, err := json.Marshal(form)
	require.NoError(t, err)
	require.NotContains(t, string(body), "hidden.test")
	require.NotContains(t, string(body), "private")
	id := form.Pending[0].ID
	state, err = load(ds.Connection(), ep.ID)
	require.NoError(t, err)
	require.Len(t, state.Applied.Routes, 1)
	require.Len(t, state.Audit, 1)
	_, err = e.review(state, id, int(user.ID))
	require.Error(t, err)
	routes, err := e.review(state, id, 88)
	require.NoError(t, err)
	require.Len(t, routes, 2)
	require.Equal(t, "7/111/web", routes[1].Source)
	state.Applied.Number++
	_, err = e.review(state, id, 88)
	require.Error(t, err)
	state.Applied.Number--
	delete(ep.UserAccessPolicies, user.ID)
	_, err = e.review(state, id, 88)
	require.Error(t, err)
	ep.UserAccessPolicies[user.ID] = portainer.AccessPolicy{}
	stack.CurrentDeploymentInfo.ConfigHash = "second"
	require.NoError(t, ds.Stack().Update(stack.ID, stack))
	_, err = e.review(state, id, 88)
	require.Error(t, err)
}

func TestDashboardCountsLiveTargetsOnly(t *testing.T) {
	r := exampleRoute()
	r.Canary = "7/111/next"
	r.CanaryPercent = 100
	v := View{State: State{Status: "Synced", Pair: Pair{Token: "test"}, Applied: Revision{Routes: []Route{r}}}, Health: map[string]protocol.Backend{backend(r): {Errors: 1}, backend(r) + "_next": {Healthy: 1, Sessions: 4, Errors: 2}}}
	v.MapHealth()
	require.Equal(t, Summary{Status: "Synced", Installed: true, Routes: 1, Errors: 3, Sessions: 4}, v.Summary())
	v.Applied.Routes[0].CanaryPercent = 50
	require.Equal(t, 1, v.Summary().Degraded)
}

func TestLostAgentNeverAcknowledgesApply(t *testing.T) {
	_, ds := datastore.MustNewTestStore(t, true, false)
	ep := &portainer.Endpoint{ID: 7, Type: portainer.AgentOnDockerEnvironment, URL: "tcp://offline:9001"}
	require.NoError(t, ds.Endpoint().Create(ep))
	e := engine{ep: ep, ds: ds}
	state := State{Status: "Synced", Generation: 4, HostID: "engine", Pair: Pair{Token: "registered"}, Applied: Revision{Number: 7}}
	require.NoError(t, e.store(&state, false))
	d, err := client.NewClientWithOpts(client.WithHost("unix://" + filepath.Join(t.TempDir(), "missing.sock")))
	require.NoError(t, err)
	defer d.Close()
	v, err := Execute(t.Context(), ds, ep, d, Request{Action: "status"}, 1)
	require.NoError(t, err)
	require.Equal(t, "Unknown", v.Status)
	_, err = Execute(t.Context(), ds, ep, d, Request{Action: "apply", HostID: "engine", Generation: 4}, 1)
	require.Error(t, err)
	after, err := load(ds.Connection(), ep.ID)
	require.NoError(t, err)
	require.Equal(t, state, after)
}
