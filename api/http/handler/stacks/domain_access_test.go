package stacks

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/docker/docker/api/types/system"
	p "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/pkg/authorization"
	"github.com/stretchr/testify/require"
)

func TestDomainStackControls(t *testing.T) {
	h, s, stack, ep := managedFixture(t)
	h.requestBouncer = security.NewRequestBouncer(t.Context(), s, nil, nil)
	ep.SecuritySettings.AllowStackManagementForRegularUsers = false
	ep.UserAccessPolicies = p.UserAccessPolicies{2: {StandaloneRole: p.StandaloneEnvironmentAdmin}}
	require.NoError(t, s.Endpoint().UpdateEndpoint(ep.ID, ep))
	require.NoError(t, s.Snapshot().Create(&p.Snapshot{EndpointID: ep.ID, Docker: &p.DockerSnapshot{SnapshotRaw: p.DockerSnapshotRaw{Info: system.Info{ID: "test", OSType: "linux"}}}}))
	require.NoError(t, s.TeamMembership().Create(&p.TeamMembership{TeamID: 42, UserID: 2, Role: p.TeamMember}))
	role := p.AccessRole{ID: 1, Name: "test", Enabled: true, Scope: "selected", Permissions: strings.Fields("environment.view stacks.view stacks.edit stacks.start config.view config.upload"), Resources: []p.AccessResource{security.StackTarget(stack)}}
	d := &p.AccessDomain{ID: ep.ID, Endpoints: []p.EndpointID{ep.ID}, DaemonID: "test", Mode: "enforced", Assignments: map[p.TeamID]int{42: 1}, Roles: []p.AccessRole{role}}
	save := func() {
		require.NoError(t, authorization.SaveAccessState(s, &p.AccessState{Revision: 1, Domains: map[p.EndpointID]*p.AccessDomain{ep.ID: d}}))
	}
	save()
	call := func(method, path, body string, code int) []byte {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, operatorRequest(method, path, body, false))
		require.Equal(t, code, w.Code, w.Body.String())
		return w.Body.Bytes()
	}
	var controls stackControlsResponse
	require.NoError(t, json.Unmarshal(call(http.MethodGet, "/stacks/1/controls", "", 200), &controls))
	require.True(t, controls.Enforced)
	require.Nil(t, controls.Policy)
	require.Contains(t, controls.Actions, "stacks.start")
	require.NotContains(t, controls.Permissions, p.StackEdit, "PUT also deploys")
	call("PUT", "/stacks/1?endpointId=1", "{}", 403)
	call("DELETE", "/stacks/1?endpointId=1", "", 403)
	call("POST", "/stacks/1/stop?endpointId=1", "", 403)
	call("POST", "/stacks/1/start?endpointId=1", "", 409)
	control, err := s.ResourceControl().ResourceControlByResourceIDAndType("1_app", p.StackResourceControl)
	require.NoError(t, err)
	require.NoError(t, s.ResourceControl().Delete(control.ID))
	call("POST", "/stacks/1/configurations", `{"Version":1,"TargetID":"web-config","Filename":"app.conf","Content":"test"}`, 200)
	call("POST", "/stacks/1/configurations/rev/rollback", `{}`, 403)
	call("POST", "/stacks/1/configurations/rev/apply", `{}`, 403)
	d.Roles[0].Resources[0].Permissions = []string{}
	save()
	call("GET", "/stacks/1/controls", "", 403)
}

func TestStackPreviewAgreesWithLegacyOperationGuards(t *testing.T) {
	h, s, stack, ep := managedFixture(t)
	ctx := &security.RestrictedRequestContext{RoleEndpointID: ep.ID, StandaloneRole: p.StandaloneStandard, UserID: 2}
	rc, err := s.ResourceControl().ResourceControlByResourceIDAndType("1_app", p.StackResourceControl)
	require.NoError(t, err)
	rc.StackPolicy.Grants[0].Actions = []p.StackAction{p.StackView, p.StackEdit}
	permissions, err := h.stackPermissions(ctx, stack, rc)
	require.NoError(t, err)
	require.NotContains(t, permissions, p.StackEdit)
	rc.StackPolicy = nil
	require.NoError(t, s.ResourceControl().Update(rc.ID, rc))
	permissions, err = h.stackPermissions(ctx, stack, rc)
	require.NoError(t, err)
	require.Contains(t, permissions, p.StackDeploy)
	require.NoError(t, s.ResourceControl().Create(&p.ResourceControl{Type: p.StackResourceControl, ResourceID: "1_other", StackPolicy: &p.StackAccessPolicy{Version: 1}}))
	permissions, err = h.stackPermissions(ctx, stack, rc)
	require.NoError(t, err)
	require.Equal(t, []p.StackAction{p.StackView}, permissions)
}

func TestDomainArchiveTargetRejectsStaleAndDeniedServices(t *testing.T) {
	stack := p.Stack{ID: 2, Name: "web", CreationDate: 123, Type: p.DockerComposeStack, EndpointID: 1}
	stacks := []p.Stack{stack}
	role := &p.AccessRole{ID: 1, Enabled: true, Scope: "selected", Permissions: strings.Fields("environment.view stacks.view vector.view archive.view archive.search"), Resources: []p.AccessResource{
		security.StackTarget(&stack),
		{Kind: "service", EndpointID: 1, ID: "2", Service: "private", Permissions: []string{}},
	}}
	access := &authorization.StandaloneAccess{Domain: &p.AccessDomain{ID: 1}, CustomRole: role}
	allow := func(source, service string) bool {
		return allowsLogSource(access, logSourceTarget(1, stacks, source, service), "archive.search")
	}
	require.True(t, allow("stack/2/123", "web"))
	require.False(t, allow("stack/2/123", "private"))
	require.False(t, allow("stack/2/122", "web"))
	require.False(t, allow("stack/1/123", "web"))
	require.False(t, allow("container/"+strings.Repeat("a", 64), ""))
}
