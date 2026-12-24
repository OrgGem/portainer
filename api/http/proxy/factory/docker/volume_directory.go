package docker

import (
	"net/http"
	"strings"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/pkg/volumebrowser"
)

// Creation is strictly volume scoped. In particular, do not interpret a
// missing volume as a host browser operation, even for a global administrator.
func (t *Transport) proxyVolumeDirectory(r *http.Request) (*http.Response, error) {
	if r.Method != http.MethodPost {
		return textError(http.StatusMethodNotAllowed, "Use POST to create a volume directory")
	}
	if t.endpoint.Type != portainer.AgentOnDockerEnvironment && t.endpoint.Type != portainer.EdgeAgentOnDockerEnvironment && !isLocalDockerVolumeBrowserEndpoint(t.endpoint) {
		return textError(http.StatusBadRequest, "Creating a directory requires a Docker Agent or local Docker socket environment")
	}
	d, err := volumebrowser.ParseDirectoryRequest(r.URL.RawQuery)
	hasBody := r.ContentLength > 0
	if !hasBody && r.ContentLength < 0 && r.Body != nil {
		var buf [1]byte
		n, _ := r.Body.Read(buf[:])
		hasBody = n > 0
		if !hasBody {
			_ = r.Body.Close()
			r.Body = http.NoBody
			r.ContentLength = 0
		}
	}
	if err != nil || hasBody || r.Header.Get("Upgrade") != "" {
		return textError(http.StatusBadRequest, "Provide a volume, an existing parent and a relative directory path")
	}

	// Use the upload authorization path, including resource controls, the
	// environment browser setting and managed-volume protections.
	resp, err := t.agentBrowseOperation(r, d.Volume)
	if err != nil {
		return nil, err
	}
	if !isLocalDockerVolumeBrowserEndpoint(t.endpoint) && ((resp.StatusCode == http.StatusNotFound && !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json")) || resp.StatusCode == http.StatusMethodNotAllowed) {
		resp.Body.Close()
		return textError(http.StatusNotImplemented, "Update the Portainer Agent on this node to create directories")
	}
	return resp, nil
}
