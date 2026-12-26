package docker

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/datastore"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/internal/authorization"
	"github.com/portainer/portainer/api/stacks/logexport"

	"github.com/docker/docker/api/types/container"
	"github.com/stretchr/testify/require"
)

func TestExecCannotGainPrivileges(t *testing.T) {
	t.Parallel()

	const (
		envAdmin portainer.UserID = 2
		operator portainer.UserID = 3
		standard portainer.UserID = 4
	)

	for _, tc := range []struct {
		name      string
		user      portainer.UserID
		role      portainer.UserRole
		body      string
		allowed   bool
		collector bool
		want      int
	}{
		{name: "operator privileged", user: operator, body: `{"Privileged":true,"Cmd":["sh"]}`, allowed: true, want: http.StatusForbidden},
		{name: "operator lower-case key", user: operator, body: `{"privileged":true,"Cmd":["sh"]}`, allowed: true, want: http.StatusForbidden},
		{name: "operator duplicate key", user: operator, body: `{"Privileged":false,"PRIVILEGED":true}`, allowed: true, want: http.StatusForbidden},
		{name: "operator plain console", user: operator, body: `{"Cmd":["sh"],"User":"root"}`, want: http.StatusCreated},
		{name: "standard when disallowed", user: standard, body: `{"Privileged":true}`, want: http.StatusForbidden},
		{name: "standard when allowed", user: standard, body: `{"Privileged":true}`, allowed: true, want: http.StatusCreated},
		{name: "environment admin", user: envAdmin, body: `{"Privileged":true}`, want: http.StatusCreated},
		{name: "environment admin with a collector", user: envAdmin, body: `{"Privileged":true}`, collector: true, want: http.StatusForbidden},
		{name: "global admin", user: 1, role: portainer.AdministratorRole, body: `{"Privileged":true}`, collector: true, want: http.StatusCreated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, ds := datastore.MustNewTestStore(t, true, false)

			var forwarded string
			srv, version := mockDockerAPIServer(t, RoutesDefinition{
				{"GET", "/containers/app/json"}: container.InspectResponse{ContainerJSONBase: &container.ContainerJSONBase{ID: "app-id"}, Config: &container.Config{}},
			})
			defer srv.Close()
			daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				forwarded = string(body)
				w.WriteHeader(http.StatusCreated)
			}))
			defer daemon.Close()

			endpoint := &portainer.Endpoint{
				ID:               1,
				URL:              srv.URL,
				Type:             portainer.DockerEnvironment,
				SecuritySettings: portainer.EndpointSecuritySettings{AllowPrivilegedModeForRegularUsers: tc.allowed},
				UserAccessPolicies: portainer.UserAccessPolicies{
					envAdmin: {StandaloneRole: portainer.StandaloneEnvironmentAdmin},
					operator: {StandaloneRole: portainer.StandaloneOperator},
					standard: {StandaloneRole: portainer.StandaloneStandard},
				},
			}
			require.NoError(t, ds.Endpoint().Create(endpoint))
			require.NoError(t, ds.ResourceControl().Create(authorization.NewPrivateResourceControl("app", portainer.ContainerResourceControl, standard)))
			if tc.collector {
				reg := logexport.CollectorRegistration{ContainerID: "collector"}
				require.NoError(t, ds.Connection().UpdateObject(logexport.Bucket, portainer.LogCollectorKey(endpoint.ID), &reg))
			}

			transport := &Transport{endpoint: endpoint, dataStore: ds, HTTPTransport: &http.Transport{}}
			request := httptest.NewRequest(http.MethodPost, daemon.URL+"/v"+version+"/containers/app/exec", strings.NewReader(tc.body))
			request = request.WithContext(security.StoreTokenData(request, &portainer.TokenData{ID: tc.user, Role: tc.role}))
			request.RequestURI = ""

			response, err := transport.proxyContainerRequest(request, "/containers/app/exec")
			if tc.want == http.StatusForbidden {
				require.ErrorIs(t, err, ErrPrivilegedModeForbidden)
				require.Empty(t, forwarded)
			} else {
				require.NoError(t, err)
				require.Equal(t, tc.body, forwarded, "the body must reach Docker unchanged")
			}
			defer response.Body.Close()
			require.Equal(t, tc.want, response.StatusCode)
		})
	}
}
