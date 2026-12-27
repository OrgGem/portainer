package docker

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/image"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/datastore"
	dockerclient "github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/stacks/logexport"
	"github.com/stretchr/testify/require"

	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/segmentio/encoding/json"
)

func TestInfrastructureEnvironmentIsGlobalAdminOnly(t *testing.T) {
	_, ds := datastore.MustNewTestStore(t, true, false)
	var psArgs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		path := r.URL.Path[strings.Index(r.URL.Path[1:], "/")+1:]
		switch path {
		case "/containers/vector/json", "/containers/app/json":
			_ = json.NewEncoder(w).Encode(container.InspectResponse{
				ContainerJSONBase: &container.ContainerJSONBase{ID: strings.Split(path, "/")[2]},
				Config:            &container.Config{Env: []string{"AGENT_SECRET=value"}},
			})
		case "/containers/vector/top", "/containers/app/top":
			psArgs = append(psArgs, r.URL.Query().Get("ps_args"))
			_, _ = io.WriteString(w, `{}`)
		default:
			w.Header().Set("Api-Version", "1.51")
		}
	}))
	defer srv.Close()

	ep := &portainer.Endpoint{ID: 1, URL: srv.URL, Type: portainer.DockerEnvironment, UserAccessPolicies: portainer.UserAccessPolicies{8: {StandaloneRole: portainer.StandaloneEnvironmentAdmin}}}
	require.NoError(t, ds.Endpoint().Create(ep))
	reg := logexport.CollectorRegistration{ContainerID: "vector", External: &logexport.ExternalCollector{}}
	require.NoError(t, ds.Connection().UpdateObject(logexport.Bucket, portainer.LogCollectorKey(ep.ID), &reg))
	transport := &Transport{endpoint: ep, dataStore: ds, dockerClientFactory: dockerclient.NewClientFactory(nil, nil), HTTPTransport: &http.Transport{}}

	get := func(path string, role portainer.UserRole) string {
		req := httptest.NewRequest(http.MethodGet, srv.URL+"/v1.51"+path, nil)
		req = req.WithContext(security.StoreTokenData(req, &portainer.TokenData{ID: 8, Role: role}))
		resp, err := transport.ProxyDockerRequest(req)
		require.NoError(t, err)
		defer func() { require.NoError(t, resp.Body.Close()) }()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return string(body)
	}

	require.NotContains(t, get("/containers/vector/json", portainer.StandardUserRole), "AGENT_SECRET")
	require.Contains(t, get("/containers/app/json", portainer.StandardUserRole), "AGENT_SECRET")
	require.Contains(t, get("/containers/vector/json", portainer.AdministratorRole), "AGENT_SECRET")

	get("/containers/vector/top?ps_args=eww", portainer.StandardUserRole)
	get("/containers/app/top?ps_args=aux", portainer.StandardUserRole)
	get("/containers/vector/top?ps_args=aux", portainer.AdministratorRole)
	require.Equal(t, []string{"", "aux", "aux"}, psArgs)
}

func TestContainerCreateCannotClaimAnotherStack(t *testing.T) {
	_, ds := datastore.MustNewTestStore(t, true, false)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/images/forged/json"):
			_ = json.NewEncoder(w).Encode(image.InspectResponse{Config: &dockerspec.DockerOCIImageConfig{
				ImageConfig: ocispec.ImageConfig{Labels: map[string]string{"com.docker.compose.project": "payments"}},
			}})
		case strings.HasSuffix(r.URL.Path, "/images/clean/json"):
			_ = json.NewEncoder(w).Encode(image.InspectResponse{})
		case strings.HasSuffix(r.URL.Path, "/containers/create"):
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"Id":"created"}`)
		default:
			w.Header().Set("Api-Version", "1.51")
		}
	}))
	defer srv.Close()

	ep := &portainer.Endpoint{ID: 1, URL: srv.URL, Type: portainer.DockerEnvironment}
	require.NoError(t, ds.Endpoint().Create(ep))
	require.NoError(t, ds.Stack().Create(&portainer.Stack{ID: 1, Name: "payments", EndpointID: ep.ID}))
	require.NoError(t, ds.Stack().Create(&portainer.Stack{ID: 2, Name: "shop", EndpointID: ep.ID}))
	require.NoError(t, ds.ResourceControl().Create(&portainer.ResourceControl{
		ResourceID: "1_shop", Type: portainer.StackResourceControl,
		UserAccesses: []portainer.UserResourceAccess{{UserID: 8}},
	}))
	transport := &Transport{endpoint: ep, dataStore: ds, dockerClientFactory: dockerclient.NewClientFactory(nil, nil), HTTPTransport: &http.Transport{}}

	create := func(body string, role portainer.UserRole) (int, error) {
		req := httptest.NewRequest(http.MethodPost, srv.URL+"/v1.51/containers/create", strings.NewReader(body))
		req = req.WithContext(security.StoreTokenData(req, &portainer.TokenData{ID: 8, Role: role}))
		resp, err := transport.decorateContainerCreationOperation(req, containerObjectIdentifier, portainer.ContainerResourceControl)
		defer func() { require.NoError(t, resp.Body.Close()) }()
		return resp.StatusCode, err
	}
	for _, body := range []string{
		`{"Image":"clean","Labels":{"com.docker.compose.project":"payments"}}`,
		`{"image":"clean","labels":{"com.docker.compose.project":"payments"}}`,
		`{"Image":"forged"}`,
	} {
		status, err := create(body, portainer.StandardUserRole)
		require.ErrorIs(t, err, ErrComposeProjectForbidden, body)
		require.Equal(t, http.StatusForbidden, status)
	}
	for _, body := range []string{
		`{"Image":"clean","Labels":{"com.docker.compose.project":"shop"}}`,
		`{"Image":"clean","Labels":{"com.docker.compose.project":"mine"}}`,
		`{"Image":"clean"}`,
	} {
		status, err := create(body, portainer.StandardUserRole)
		require.NoError(t, err, body)
		require.Equal(t, http.StatusCreated, status)
	}
	status, err := create(`{"Image":"forged"}`, portainer.AdministratorRole)
	require.NoError(t, err)
	require.Equal(t, http.StatusCreated, status)
}
