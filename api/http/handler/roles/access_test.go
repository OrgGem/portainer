package roles

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	p "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/datastore"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/stacks/stackutils"
	"github.com/portainer/portainer/pkg/authorization"
	"github.com/stretchr/testify/require"
)

type adminOnly struct{ security.BouncerService }

func (adminOnly) AdminAccess(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, err := security.RetrieveTokenData(r)
		if err != nil || token.Role != p.AdministratorRole {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

type fixture struct {
	t *testing.T
	*Handler
}

func (f fixture) endpoint(id p.EndpointID, daemon string) {
	f.t.Helper()
	kind := p.DockerEnvironment
	if id > 1 {
		kind = p.AgentOnDockerEnvironment
	}
	require.NoError(f.t, f.DataStore.Endpoint().Create(&p.Endpoint{ID: id, Type: kind, Name: fmt.Sprintf("env-%d", id), UserAccessPolicies: p.UserAccessPolicies{2: {RoleID: 1}}}))
	s := &p.Snapshot{EndpointID: id, Docker: &p.DockerSnapshot{}}
	s.Docker.SnapshotRaw.Info.ID = daemon
	s.Docker.SnapshotRaw.Info.OSType = "linux"
	require.NoError(f.t, f.DataStore.Snapshot().Create(s))
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	_, store := datastore.MustNewTestStore(t, true, false)
	h := NewHandler(adminOnly{})
	h.DataStore = store
	f := fixture{t, h}
	for _, u := range []p.User{{ID: 1, Username: "admin", Role: p.AdministratorRole, Password: "DO-NOT-EXPOSE"}, {ID: 2, Username: "dev", Role: p.StandardUserRole}, {ID: 3, Username: "ops", Role: p.StandardUserRole}, {ID: 4, Username: "admin2", Role: p.AdministratorRole}} {
		require.NoError(t, store.User().Update(u.ID, &u))
	}
	for i, name := range []string{"Dev", "Ops"} {
		id := p.TeamID(i + 1)
		require.NoError(t, store.Team().Update(id, &p.Team{ID: id, Name: name}))
		require.NoError(t, store.TeamMembership().Create(&p.TeamMembership{UserID: 2, TeamID: id, Role: p.TeamMember}))
	}
	f.endpoint(1, "shared")
	f.endpoint(2, "shared")
	f.endpoint(3, "other")
	require.NoError(t, store.Stack().Create(&p.Stack{ID: 7, Name: "orders", Type: p.DockerComposeStack, EndpointID: 1, AutoUpdate: &p.AutoUpdateSettings{Webhook: "DO-NOT-EXPOSE", JobID: "DO-NOT-EXPOSE"}}))
	require.NoError(t, store.Stack().Create(&p.Stack{ID: 8, Name: "approval", Type: p.DockerComposeStack, EndpointID: 2, GitApprovalRequired: true, AutoUpdate: &p.AutoUpdateSettings{Webhook: "DO-NOT-EXPOSE"}}))
	require.NoError(t, store.Webhook().Create(&p.Webhook{Token: "DO-NOT-EXPOSE", EndpointID: 1}))
	require.NoError(t, store.ResourceControl().Create(authorization.NewPublicResourceControl(stackutils.ResourceControlID(1, "orders"), p.StackResourceControl)))
	return f
}

func (f fixture) callAs(method, path string, payload any, id p.UserID) *httptest.ResponseRecorder {
	b, _ := json.Marshal(payload)
	r := httptest.NewRequest(method, "/roles/"+path, bytes.NewReader(b))
	role := p.AdministratorRole
	if id == 2 {
		role = p.StandardUserRole
	}
	r = r.WithContext(security.StoreTokenData(r, &p.TokenData{ID: id, Role: role}))
	w := httptest.NewRecorder()
	f.ServeHTTP(w, r)
	return w
}

func (f fixture) call(method, path string, payload any, code int, out any) {
	f.t.Helper()
	w := f.callAs(method, path, payload, 1)
	require.Equal(f.t, code, w.Code, "%s %s: %s", method, path, w.Body.String())
	require.NotContains(f.t, w.Body.String(), "DO-NOT-EXPOSE")
	if out != nil {
		require.NoError(f.t, json.Unmarshal(w.Body.Bytes(), out))
	}
}
func (f fixture) matrix() matrix {
	f.t.Helper()
	var m matrix
	f.call("GET", "assignments", nil, 200, &m)
	return m
}

func (f fixture) prepare(c change) change {
	f.t.Helper()
	c.Revision = f.matrix().Revision
	var p preview
	f.call("POST", "preview", c, 200, &p)
	require.NotEmpty(f.t, p.Token)
	c.Token = p.Token
	c.Acknowledge = p.RequiresAcknowledgement
	return c
}

func (f fixture) apply(c change) preview {
	f.t.Helper()
	c = f.prepare(c)
	var result preview
	f.call("POST", "apply", c, 200, &result)
	require.Equal(f.t, c.Revision+1, result.Revision)
	return result
}

func (f fixture) role(ep p.EndpointID, name string) p.AccessRole {
	f.t.Helper()
	r := authorization.AccessTemplates()[0]
	r.Name = name
	d := f.apply(change{Action: "role.create", EndpointID: ep, Role: &r}).Domain
	return d.Roles[len(d.Roles)-1]
}

func TestMatrixAdminOnlyAndSecretFree(t *testing.T) {
	f := newFixture(t)
	for _, path := range []string{"assignments", "history", "environments/1"} {
		require.Equal(t, 403, f.callAs("GET", path, nil, 2).Code)
	}
	for _, path := range []string{"preview", "apply", "check", "migrations/preview", "migrations/apply", "migrations/rollback", "environments/1"} {
		require.Equal(t, 403, f.callAs("POST", path, nil, 2).Code)
	}
	for _, method := range []string{"PUT", "DELETE"} {
		require.Equal(t, 403, f.callAs(method, "environments/1/1", nil, 2).Code)
	}
	m := f.matrix()
	require.Len(t, m.Environments, 3)
	require.Equal(t, p.EndpointID(1), m.Environments[1].DomainID)
	require.Len(t, m.Members, 2)
	require.Len(t, m.Stacks, 2)
	require.NotEmpty(t, m.Features)
	require.NotEmpty(t, m.Templates)
	require.Empty(t, m.Domains)
	var legacy p.AccessDomain
	f.call("GET", "environments/2", nil, 200, &legacy)
	require.Equal(t, "legacy", legacy.Mode)
	require.Equal(t, []p.EndpointID{1, 2}, legacy.Endpoints)
	f.call("POST", "preview", map[string]any{"Action": "compare", "EndpointID": 1, "Privileges": "admin"}, 400, nil)
	f.call("POST", "preview", change{Action: "compare", EndpointID: 999}, 404, nil)
	f.call("POST", "migrations/preview", change{Action: "member.add", TeamID: 1, UserID: 3}, 400, nil)
}

func TestMigrationPreviewRevalidatesAndRollsBack(t *testing.T) {
	f := newFixture(t)
	c := change{Action: "compare", EndpointID: 2}
	var compare preview
	f.call("POST", "migrations/preview", c, 200, &compare)
	require.Len(t, compare.Automation, 4)
	require.Contains(t, compare.Automation[3].Impact, "approval")
	require.True(t, compare.RequiresAcknowledgement)
	require.Len(t, compare.Changes, 2)
	require.Contains(t, compare.Changes[0].Before, "direct")
	require.Contains(t, compare.Changes[0].Before, "orders")
	require.Empty(t, f.matrix().Domains, "a preview must not write")
	c.Token = compare.Token
	f.call("POST", "migrations/apply", c, 400, nil)
	c.Acknowledge = true
	require.Equal(t, 409, f.callAs("POST", "apply", c, 4).Code, "previews must not transfer between administrators")
	require.NoError(t, f.DataStore.Webhook().Create(&p.Webhook{EndpointID: 2, Token: "DO-NOT-EXPOSE"}))
	f.call("POST", "apply", c, 409, nil)
	f.call("POST", "migrations/apply", f.prepare(c), 200, nil)
	require.Equal(t, "comparison", f.matrix().Domains[0].Mode)
	r := f.role(2, "Viewer")
	f.apply(change{Action: "assign", EndpointID: 2, TeamID: 1, RoleID: r.ID})
	_, enforced, err := authorization.CheckAccess(f.DataStore, 2, 1, "environment.view", p.AccessResource{})
	require.NoError(t, err)
	require.False(t, enforced)
	enforce := f.prepare(change{Action: "enforce", EndpointID: 2})
	f.call("POST", "migrations/apply", enforce, 200, nil)
	m := f.matrix()
	require.NotEmpty(t, m.Domains[0].Snapshot)
	require.Equal(t, "enforced", m.Domains[0].Mode)
	require.Equal(t, "allowed", m.Decisions[1][2].Status)
	for _, ep := range []p.EndpointID{1, 2} {
		decision, active, err := authorization.CheckAccess(f.DataStore, 2, ep, "stacks.view", p.AccessResource{Kind: "stack", ID: "7", EndpointID: 1})
		require.NoError(t, err)
		require.True(t, active)
		require.Equal(t, "allowed", decision.Status)
	}
	f.call("POST", "apply", enforce, 409, nil)
	f.call("POST", "migrations/rollback", f.prepare(change{Action: "rollback", EndpointID: 1}), 200, nil)
	require.Equal(t, "comparison", f.matrix().Domains[0].Mode)
	f.apply(change{Action: "enforce", EndpointID: 1})
	f.apply(change{Action: "member.remove", TeamID: 1, UserID: 2})
	f.call("POST", "preview", change{Revision: f.matrix().Revision, Action: "rollback", EndpointID: 2}, 409, nil)
	require.Equal(t, "enforced", f.matrix().Domains[0].Mode)
	var events []p.AccessEvent
	f.call("GET", "history", nil, 200, &events)
	require.Len(t, events, f.matrix().Revision)
	require.Equal(t, "member.remove", events[0].Action)
	require.Equal(t, p.UserID(1), events[0].ActorID)
	require.Contains(t, events[0].After, "member false")
}

func TestRoleCRUDAndCheck(t *testing.T) {
	f := newFixture(t)
	r := authorization.AccessTemplates()[0]
	r.Scope = "selected"
	r.Resources = []p.AccessResource{{Kind: "stack", EndpointID: 3, ID: "7"}}
	create := change{Action: "role.create", EndpointID: 1, Role: &r}
	f.call("POST", "preview", create, 400, nil)
	r.Resources[0].EndpointID = 1
	create = f.prepare(create)
	r.Name = "Tampered"
	f.call("POST", "apply", create, 409, nil)
	r.Name = "Viewer"
	var saved preview
	f.call("POST", "environments/2", create, 400, nil)
	f.call("POST", "environments/1", create, 200, &saved)
	r = saved.Domain.Roles[0]
	require.Equal(t, 1, r.Version)
	require.NotZero(t, r.ID)
	path := fmt.Sprintf("environments/1/%d", r.ID)
	f.apply(change{Action: "assign", EndpointID: 1, TeamID: 1, RoleID: r.ID})
	f.call("POST", "preview", change{Action: "role.delete", Revision: f.matrix().Revision, EndpointID: 1, RoleID: r.ID}, 409, nil)
	f.apply(change{Action: "enforce", EndpointID: 1})
	check := func(ep int, action string, target p.AccessResource, status int, want string) {
		t.Helper()
		var out struct{ Decision p.AccessDecision }
		w := f.callAs("POST", "check", map[string]any{"EndpointID": ep, "UserID": 2, "Action": action, "Target": target}, 1)
		require.Equal(t, status, w.Code, w.Body.String())
		if status == 200 {
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
			require.Equal(t, want, out.Decision.Status)
		}
	}
	check(1, "stacks.view", r.Resources[0], 200, "allowed")
	check(1, "stacks.view", p.AccessResource{Kind: "stack", ID: "8", EndpointID: 2}, 200, "denied")
	check(1, "stacks.view", p.AccessResource{Kind: "stack", ID: "9", EndpointID: 3}, 400, "")
	check(1, "invented", p.AccessResource{}, 400, "")
	check(1, "stacks.view", p.AccessResource{Kind: "volume", ID: "orders"}, 400, "")
	r.Enabled = false
	update := change{Action: "role.update", EndpointID: 1, Role: &r}
	f.call("PUT", path, f.prepare(update), 200, &saved)
	require.Equal(t, 2, saved.Domain.Roles[0].Version)
	update.Revision = saved.Revision
	f.call("POST", "preview", update, 409, nil)
	f.call("POST", "preview", change{Revision: saved.Revision, Action: "assign", TeamID: 2, EndpointID: 1, RoleID: r.ID}, 400, nil)
	check(1, "stacks.view", r.Resources[0], 200, "denied")
	f.apply(change{Action: "assign", EndpointID: 1, TeamID: 1})
	f.call("DELETE", path, f.prepare(change{Action: "role.delete", EndpointID: 1, RoleID: r.ID}), 200, nil)
	require.Empty(t, f.matrix().Domains[0].Roles)
}

func TestAtomicAssignmentsConflictResolutionAndRevocation(t *testing.T) {
	f := newFixture(t)
	a, b, c := f.role(1, "Developers"), f.role(1, "Operators"), f.role(3, "Remote")
	bulk := change{Action: "assign", Assignments: []assignment{{1, 1, a.ID}, {3, 1, c.ID}, {2, 2, b.ID}}}
	f.apply(bulk)
	require.Equal(t, "conflict", f.matrix().Decisions[1][2].Reason)
	require.Equal(t, "allowed", f.matrix().Decisions[3][2].Status)
	enforce := change{Action: "enforce", EndpointID: 1}
	f.call("POST", "apply", f.prepare(enforce), 409, nil)
	enforce.Selections = []selection{{1, 2, 2}}
	f.apply(enforce)
	require.Equal(t, b.ID, f.matrix().Decisions[1][2].RoleID)
	f.apply(change{Action: "member.remove", TeamID: 2, UserID: 2})
	require.Equal(t, "pending", f.matrix().Decisions[1][2].Reason)
	f.apply(change{Action: "member.add", TeamID: 2, UserID: 2})
	require.Equal(t, "pending", f.matrix().Decisions[1][2].Reason, "re-adding membership must not resurrect an old choice")
	f.apply(change{Action: "select", EndpointID: 1, UserID: 2, TeamID: 1})
	require.Equal(t, a.ID, f.matrix().Decisions[1][2].RoleID)
	bulk.Revision = f.matrix().Revision
	bulk.Assignments = []assignment{{1, 1, a.ID}, {2, 1, b.ID}}
	f.call("POST", "preview", bulk, 400, nil)
	bulk.Assignments = []assignment{{1, 1, b.ID}, {3, 1, b.ID}}
	f.call("POST", "preview", bulk, 400, nil)
	require.Equal(t, a.ID, f.matrix().Decisions[1][2].RoleID)
}

func TestExternalMembershipAndConcurrentApply(t *testing.T) {
	f := newFixture(t)
	require.NoError(t, f.DataStore.UpdateTx(func(tx dataservices.DataStoreTx) error {
		s, err := authorization.ReadAccessState(tx)
		if err != nil {
			return err
		}
		s.Pending = []p.AccessMember{{UserID: 3, TeamID: 1, Source: "ldap"}, {UserID: 3, TeamID: 2, Source: "oauth"}}
		return authorization.SaveAccessState(tx, s)
	}))
	f.apply(change{Action: "member.reject", UserID: 3, TeamID: 2})
	require.Len(t, f.matrix().Pending, 1)
	add := f.prepare(change{Action: "member.add", UserID: 3, TeamID: 1})
	var wg sync.WaitGroup
	var codes [2]int
	for i := range codes {
		wg.Add(1)
		go func() { defer wg.Done(); codes[i] = f.callAs("POST", "apply", add, 1).Code }()
	}
	wg.Wait()
	require.ElementsMatch(t, []int{200, 409}, codes)
	m := f.matrix()
	require.Empty(t, m.Pending)
	require.Len(t, m.Members, 3)
	require.Len(t, m.External, 1)
	require.Equal(t, "ldap", m.External[0].Source)
	f.apply(change{Action: "member.remove", UserID: 3, TeamID: 1})
	require.Empty(t, f.matrix().External)
}

func TestLinkAliasAndRefuseIdentityDrift(t *testing.T) {
	f := newFixture(t)
	r := f.role(1, "Viewer")
	f.apply(change{Action: "assign", EndpointID: 1, TeamID: 1, RoleID: r.ID})
	f.apply(change{Action: "enforce", EndpointID: 1})
	f.endpoint(4, "shared")
	active := func() string {
		decision, enforced, err := authorization.CheckAccess(f.DataStore, 2, 4, "environment.view", p.AccessResource{})
		require.NoError(t, err)
		require.True(t, enforced)
		return decision.Status
	}
	require.NotEqual(t, "allowed", active())
	f.apply(change{Action: "link", EndpointID: 4})
	require.Equal(t, "allowed", active())
	snapshot, err := f.DataStore.Snapshot().Read(4)
	require.NoError(t, err)
	snapshot.Docker.SnapshotRaw.Info.ID = "other"
	require.NoError(t, f.DataStore.Snapshot().Update(4, snapshot))
	f.call("POST", "preview", change{Action: "link", Revision: f.matrix().Revision, EndpointID: 1}, 409, nil)
	require.NotEqual(t, "allowed", active())
}

func TestDiscardOnlyDraftAndPreserveLegacy(t *testing.T) {
	f := newFixture(t)
	role := f.role(1, "Viewer")
	f.apply(change{Action: "assign", EndpointID: 1, TeamID: 1, RoleID: role.ID})
	f.apply(change{Action: "enforce", EndpointID: 1})
	f.call("POST", "preview", change{Action: "discard", EndpointID: 2, Revision: f.matrix().Revision}, 409, nil)
	f.apply(change{Action: "rollback", EndpointID: 1})
	discard := f.prepare(change{Action: "discard", EndpointID: 2})
	require.True(t, discard.Acknowledge)
	discard.Acknowledge = false
	f.call("POST", "apply", discard, 400, nil)
	discard.Acknowledge = true
	f.call("POST", "apply", discard, 200, nil)
	require.Empty(t, f.matrix().Domains)
	ep, err := f.DataStore.Endpoint().Endpoint(1)
	require.NoError(t, err)
	require.Contains(t, ep.UserAccessPolicies, p.UserID(2))
	d, _, err := authorization.ReadAccessDomain(f.DataStore, 2)
	require.NoError(t, err)
	require.Nil(t, d)
}

func TestMembershipShowsLegacyAndNonDockerImpact(t *testing.T) {
	f := newFixture(t)
	group := p.EndpointGroup{ID: 21, Name: "Group", TeamAccessPolicies: p.TeamAccessPolicies{1: {RoleID: 1}}}
	require.NoError(t, f.DataStore.EndpointGroup().Update(group.ID, &group))
	require.NoError(t, f.DataStore.Endpoint().Create(&p.Endpoint{ID: 17, Name: "Kubernetes lab", GroupID: group.ID, Type: p.KubernetesLocalEnvironment}))
	ep, err := f.DataStore.Endpoint().Endpoint(3)
	require.NoError(t, err)
	ep.GroupID = group.ID
	require.NoError(t, f.DataStore.Endpoint().UpdateEndpoint(3, ep))
	require.Len(t, f.matrix().Environments, 3)
	r := f.role(1, "Viewer")
	f.apply(change{Action: "assign", TeamID: 1, RoleID: r.ID, EndpointID: 1})
	c := change{Action: "member.add", TeamID: 1, UserID: 3, Revision: f.matrix().Revision}
	var impact preview
	f.call("POST", "preview", c, 200, &impact)
	require.Contains(t, fmt.Sprint(impact.Warnings), "Kubernetes lab")
	require.Contains(t, fmt.Sprint(impact.Warnings), "No access → standard")
	require.Contains(t, impact.Changes[0].After, "proposed")
	c.Token, c.Acknowledge = impact.Token, true
	group.TeamAccessPolicies = nil
	require.NoError(t, f.DataStore.EndpointGroup().Update(group.ID, &group))
	f.call("POST", "apply", c, 409, nil)
	require.Len(t, f.matrix().Members, 2)
}

func TestCheckUsesVerifiedComposeServiceOnly(t *testing.T) {
	f := newFixture(t)
	stack, err := f.DataStore.Stack().Read(7)
	require.NoError(t, err)
	stack.ProjectPath, stack.EntryPoint = t.TempDir(), "compose.yml"
	require.NoError(t, os.WriteFile(filepath.Join(stack.ProjectPath, stack.EntryPoint), []byte("services:\n  api:\n    image: example\n"), 0600))
	require.NoError(t, f.DataStore.Stack().Update(7, stack))
	id := strings.Repeat("a", 64)
	snapshot, err := f.DataStore.Snapshot().Read(1)
	require.NoError(t, err)
	container := p.DockerContainerSnapshot{}
	container.ID = id
	container.Labels = map[string]string{"com.docker.compose.project": "orders", "com.docker.compose.service": "api"}
	snapshot.Docker.SnapshotRaw.Containers = []p.DockerContainerSnapshot{container}
	require.NoError(t, f.DataStore.Snapshot().Update(1, snapshot))
	role := p.AccessRole{Name: "Logs", Enabled: true, Permissions: []string{"environment.view", "containers.view", "containers.logs"}, Scope: "selected", Resources: []p.AccessResource{{Kind: "service", ID: "7", EndpointID: 1, Service: "api"}}}
	d := f.apply(change{Action: "role.create", EndpointID: 1, Role: &role}).Domain
	f.apply(change{Action: "assign", EndpointID: 1, TeamID: 1, RoleID: d.Roles[0].ID})
	q := checkRequest{EndpointID: 1, UserID: 2, Action: "containers.logs", Target: p.AccessResource{Kind: "container", ID: id}}
	var result checkResponse
	f.call("POST", "check", q, 200, &result)
	require.Equal(t, "allowed", result.Decision.Status)
	q.Target.ID = id[:12]
	f.call("POST", "check", q, 200, &result)
	require.Equal(t, "denied", result.Decision.Status)
	q.Target.Service = "api"
	f.call("POST", "check", q, 400, nil)
}

func TestRollbackRefusesChangedLegacyOrPendingAccess(t *testing.T) {
	for _, scenario := range []string{"legacy", "pending"} {
		t.Run(scenario, func(t *testing.T) {
			f := newFixture(t)
			role := f.role(1, "View")
			f.apply(change{Action: "assign", EndpointID: 1, TeamID: 1, RoleID: role.ID})
			f.apply(change{Action: "enforce", EndpointID: 1})
			switch scenario {
			case "legacy":
				rc, err := f.DataStore.ResourceControl().ResourceControlByResourceIDAndType(stackutils.ResourceControlID(1, "orders"), p.StackResourceControl)
				require.NoError(t, err)
				rc.Public = false
				require.NoError(t, f.DataStore.ResourceControl().Update(rc.ID, rc))
			case "pending":
				require.NoError(t, f.DataStore.UpdateTx(func(tx dataservices.DataStoreTx) error {
					s, err := authorization.ReadAccessState(tx)
					if err != nil {
						return err
					}
					s.Pending = append(s.Pending, p.AccessMember{TeamID: 1, UserID: 3, Source: "ldap"})
					s.Revision++
					return authorization.SaveAccessState(tx, s)
				}))
			}
			f.call("POST", "migrations/preview", change{Action: "rollback", Revision: f.matrix().Revision, EndpointID: 1}, 409, nil)
		})
	}
}

func TestReconcileOnlyAfterCommittedMembershipChange(t *testing.T) {
	f := newFixture(t)
	var counts []int
	f.ReconcileMemberships = func(user p.UserID, changed ...p.TeamID) {
		require.Equal(t, p.UserID(3), user)
		require.Equal(t, []p.TeamID{1}, changed)
		rows, err := f.DataStore.TeamMembership().TeamMembershipsByUserID(user)
		require.NoError(t, err)
		counts = append(counts, len(rows))
	}
	add := f.prepare(change{Action: "member.add", UserID: 3, TeamID: 1})
	require.Empty(t, counts)
	f.call("POST", "apply", add, 200, nil)
	f.call("POST", "apply", add, 409, nil)
	f.apply(change{Action: "member.remove", UserID: 3, TeamID: 1})
	require.Equal(t, []int{1, 0}, counts)
}
