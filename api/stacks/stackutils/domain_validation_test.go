package stackutils

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	dockerclient "github.com/docker/docker/client"
	p "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/pkg/authorization"
	"github.com/stretchr/testify/require"
)

func TestScopedComposeCannotInheritLegacyHostPrivileges(t *testing.T) {
	settings := &p.EndpointSecuritySettings{AllowPrivilegedModeForRegularUsers: true, AllowHostNamespaceForRegularUsers: true, AllowBindMountsForRegularUsers: true}
	for _, test := range []struct{ spec, reason string }{
		{"privileged: true", "privileged"},
		{"network_mode: host", "namespaces"},
		{"pid: 'container:collector'", "namespaces"},
		{"volumes: ['/var/run/docker.sock:/var/run/docker.sock']", "bind-mount"},
		{"volumes: ['data:/data']\nvolumes:\n  data:\n    external: true", "project-local"},
	} {
		c := StackFileValidationConfig{StackName: "app", Content: []byte("services:\n  web:\n    image: nginx\n    " + test.spec + "\n"), SecuritySettings: settings, NetworkAccess: &NetworkAccess{DomainAccess: &authorization.StandaloneAccess{}}}
		require.ErrorContains(t, IsValidStackFile(t.Context(), c), test.reason)
	}
	require.True(t, settings.AllowPrivilegedModeForRegularUsers)
}

func TestScopedComposeCannotMountAnotherProjectsVolume(t *testing.T) {
	// "data" of stack "app_db" resolves to the same name as "db_data" of "app".
	for name, test := range map[string]struct {
		existing string
		allowed  bool
	}{
		"not created yet":    {allowed: true},
		"own volume":         {existing: `{"Name":"app_db_data","Driver":"local","Labels":{"com.docker.compose.project":"app"}}`, allowed: true},
		"another stack":      {existing: `{"Name":"app_db_data","Driver":"local","Labels":{"com.docker.compose.project":"app_db"}}`},
		"created by no one":  {existing: `{"Name":"app_db_data","Driver":"local"}`},
		"daemon unavailable": {existing: "error"},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case !strings.HasSuffix(r.URL.Path, "/volumes/app_db_data") || test.existing == "":
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte(`{"message":"not found"}`))
				case test.existing == "error":
					w.WriteHeader(http.StatusInternalServerError)
					_, _ = w.Write([]byte(`{"message":"boom"}`))
				default:
					_, _ = w.Write([]byte(test.existing))
				}
			}))
			defer server.Close()
			client, err := dockerclient.NewClientWithOpts(dockerclient.WithHost("tcp://"+server.Listener.Addr().String()), dockerclient.WithVersion("1.51"))
			require.NoError(t, err)
			defer func() { _ = client.Close() }()

			err = IsValidStackFile(t.Context(), StackFileValidationConfig{
				Content:          []byte("services:\n  web:\n    image: nginx\n    volumes: ['db_data:/data']\nvolumes:\n  db_data: {}\n"),
				SecuritySettings: &p.EndpointSecuritySettings{},
				StackName:        "app",
				DockerClient:     client,
				NetworkAccess:    &NetworkAccess{DomainAccess: &authorization.StandaloneAccess{}},
			})
			// The default network is checked after the volumes and also does not exist.
			if test.allowed {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, "db_data")
			}
		})
	}
}
