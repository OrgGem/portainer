package stackutils

import (
	"testing"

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
