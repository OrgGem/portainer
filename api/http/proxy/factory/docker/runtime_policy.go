package docker

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/docker/docker/api/types/container"
	portainer "github.com/portainer/portainer/api"
	dockertypes "github.com/portainer/portainer/api/docker"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	httprequest "github.com/portainer/portainer/pkg/libhttp/request"
)

// Called only after normal Docker authorization. Hold the gate until Docker
// has processed the create, so a concurrent stack sees the new allocation.
func (t *Transport) prepareRuntimeRequest(r *http.Request) (*runtimepolicy.Admission, error) {
	if r.Method != http.MethodPost || !runtimepolicy.Eligible(t.endpoint) {
		return nil, nil
	}
	path := httprequest.TrimDockerVersion(r.URL.Path)
	hasGates := runtimepolicy.HasGates()
	if path == "/build" && hasGates {
		cli, err := t.dockerClientFactory.CreateClient(t.endpoint, r.Header.Get(portainer.PortainerAgentTargetHeader), nil)
		if err != nil {
			return nil, err
		}
		defer cli.Close()
		return nil, runtimepolicy.CheckUnmanagedBuild(r.Context(), cli)
	}
	target, ok := strings.CutPrefix(path, "/containers/")
	if !ok {
		return nil, nil
	}
	id, update := strings.CutSuffix(target, "/update")
	if target != "create" && (!update || id == "") {
		return nil, nil
	}
	policy, err := dockertypes.RuntimePolicy(t.dataStore, t.endpoint)
	if err != nil || (!hasGates && policy == (portainer.RuntimeResourcePolicy{})) {
		return nil, err
	}
	// Turning off automatic limits applies to new containers. Existing
	// reservations stay valid until recreation, even across a later re-enable.
	if !policy.Enabled && !update && !hasGates {
		return nil, clearCopiedReservation(r)
	}
	cli, err := t.dockerClientFactory.CreateClient(t.endpoint, r.Header.Get(portainer.PortainerAgentTargetHeader), nil)
	if err != nil {
		return nil, err
	}
	defer cli.Close()
	if update {
		current, err := cli.ContainerInspect(r.Context(), id)
		if err != nil {
			return nil, err
		}
		if current.Config == nil || current.Config.Labels[runtimepolicy.Label] == "" {
			return nil, nil
		}
		return nil, limitUpdate(r, current)
	}
	admission, err := runtimepolicy.Begin(r.Context(), cli, policy)
	if err != nil {
		return nil, err
	}
	if admission == nil {
		if !policy.Enabled && policy != (portainer.RuntimeResourcePolicy{}) {
			return nil, clearCopiedReservation(r)
		}
		return nil, nil
	}
	if err := limitCreate(r, admission); err != nil {
		admission.Close()
		return nil, err
	}
	return admission, nil
}

// Modify only resource fields. A Docker client may supply fields newer than
// this server's SDK, including values too large for a JSON float64.
type dockerFields map[string]json.RawMessage

func (fields dockerFields) get(name string, out any) error {
	found := false
	for key, raw := range fields {
		if strings.EqualFold(key, name) {
			if found {
				return errors.New("ambiguous Docker field: " + name)
			}
			found = true
			if err := json.Unmarshal(raw, out); err != nil {
				return err
			}
		}
	}
	return nil
}

func (fields dockerFields) set(name string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	for key := range fields {
		if strings.EqualFold(key, name) {
			delete(fields, key)
		}
	}
	fields[name] = data
	return nil
}

func readDockerFields(r *http.Request) (dockerFields, error) {
	if r.Body == nil {
		return nil, errors.New("missing Docker request body")
	}
	defer r.Body.Close()
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	var fields dockerFields
	if err = json.Unmarshal(data, &fields); err != nil || fields == nil {
		return nil, errors.New("invalid Docker request body")
	}
	return fields, nil
}

func (fields dockerFields) write(r *http.Request) error {
	data, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	r.Body = io.NopCloser(bytes.NewReader(data))
	r.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(data)), nil }
	r.ContentLength = int64(len(data))
	r.Header.Del("Content-Length")
	r.TransferEncoding = nil
	return nil
}

// A Docker duplicate/redeploy can copy the source container's labels.
func clearCopiedReservation(r *http.Request) error {
	if r.Body == nil {
		return nil
	}
	body, err := io.ReadAll(r.Body)
	r.Body.Close()
	if err != nil {
		return err
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	if !bytes.Contains(body, []byte(runtimepolicy.Label)) {
		return nil
	}
	var fields dockerFields
	if err := json.Unmarshal(body, &fields); err != nil {
		return err
	}
	var labels map[string]string
	if err := fields.get("Labels", &labels); err != nil {
		return err
	}
	if _, ok := labels[runtimepolicy.Label]; !ok {
		return nil
	}
	delete(labels, runtimepolicy.Label)
	if err := fields.set("Labels", labels); err != nil {
		return err
	}
	return fields.write(r)
}

func limitCreate(r *http.Request, admission *runtimepolicy.Admission) error {
	fields, err := readDockerFields(r)
	if err != nil {
		return err
	}
	var host container.HostConfig
	if err := fields.get("HostConfig", &host); err != nil {
		return err
	}
	var labels map[string]string
	if err := fields.get("Labels", &labels); err != nil {
		return err
	}
	if labels == nil {
		labels = make(map[string]string)
	}
	if err := admission.ApplyTo(&host, labels, 1, r.URL.Query().Get("name"), labels["com.docker.compose.project"], labels["com.docker.compose.service"]); err != nil {
		return err
	}
	var config dockerFields
	if err := fields.get("HostConfig", &config); err != nil {
		return err
	}
	if config == nil {
		config = make(dockerFields)
	}
	values := map[string]any{"NanoCpus": host.NanoCPUs, "CpuQuota": host.CPUQuota, "Memory": host.Memory, "MemorySwap": host.MemorySwap}
	if host.StorageOpt != nil {
		values["StorageOpt"] = host.StorageOpt
	}
	if host.LogConfig.Type != "" {
		values["LogConfig"] = host.LogConfig
	}
	for key, value := range values {
		if err := config.set(key, value); err != nil {
			return err
		}
	}
	if err := fields.set("HostConfig", config); err != nil {
		return err
	}
	if err := fields.set("Labels", labels); err != nil {
		return err
	}
	return fields.write(r)
}

func limitUpdate(r *http.Request, current container.InspectResponse) error {
	fields, err := readDockerFields(r)
	if err != nil {
		return err
	}
	var u container.Resources
	for key, dest := range map[string]*int64{"NanoCpus": &u.NanoCPUs, "CpuQuota": &u.CPUQuota, "CpuPeriod": &u.CPUPeriod, "Memory": &u.Memory, "MemorySwap": &u.MemorySwap} {
		if err := fields.get(key, dest); err != nil {
			return err
		}
	}
	if err := runtimepolicy.CheckUpdate(current, &u); err != nil {
		return err
	}
	if u.MemorySwap != 0 {
		if err := fields.set("MemorySwap", u.MemorySwap); err != nil {
			return err
		}
	}
	return fields.write(r)
}
