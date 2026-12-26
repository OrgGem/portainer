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
	id, update, matched := containerMutation(path)
	if !matched || r.Body == nil || r.Body == http.NoBody {
		return nil, nil
	}
	policy, err := dockertypes.RuntimePolicy(t.dataStore, t.endpoint)
	if err != nil {
		return nil, err
	}
	unconfigured := policy == (portainer.RuntimeResourcePolicy{})
	if !hasGates && unconfigured && !runtimepolicy.HasManagedHistory() {
		return nil, nil
	}
	// Updates unrelated to quotas need neither Docker inspect nor a host
	// lock. Retained hard limits are checked even when settings are off.
	if update {
		return t.prepareLimitUpdate(r, id, hasGates, unconfigured)
	}
	if !policy.Enabled && !hasGates {
		return nil, clearCopiedReservation(r)
	}
	cli, err := t.dockerClientFactory.CreateClient(t.endpoint, r.Header.Get(portainer.PortainerAgentTargetHeader), nil)
	if err != nil {
		return nil, err
	}
	defer cli.Close()
	admission, err := runtimepolicy.Begin(r.Context(), cli, policy)
	if err != nil {
		return nil, err
	}
	if admission == nil {
		if !policy.Enabled {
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
	data, err := containerDocument(r)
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
	fields, err := readDockerFields(r)
	if err != nil {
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
	values := map[string]any{
		"NanoCpus": host.NanoCPUs, "CpuQuota": host.CPUQuota, "CpuPeriod": host.CPUPeriod,
		"Memory": host.Memory, "MemorySwap": host.MemorySwap,
	}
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
	if err := fields.write(r); err != nil {
		return err
	}
	// Preserve capacity through the Docker round trip without blocking
	// sampling or independent operations on the same daemon.
	return admission.ReserveDeployment()
}

func (t *Transport) prepareLimitUpdate(r *http.Request, id string, hasGates, unconfigured bool) (*runtimepolicy.Admission, error) {
	fields, err := readDockerFields(r)
	if err != nil {
		return nil, err
	}
	var u container.Resources
	resourceFields := map[string]*int64{
		"NanoCpus": &u.NanoCPUs, "CpuQuota": &u.CPUQuota, "CpuPeriod": &u.CPUPeriod,
		"Memory": &u.Memory, "MemorySwap": &u.MemorySwap, "MemoryReservation": &u.MemoryReservation,
	}
	changesLimits := false
	for key, dest := range resourceFields {
		if err := fields.get(key, dest); err != nil {
			return nil, err
		}
		changesLimits = changesLimits || *dest != 0
	}
	if !changesLimits {
		return nil, nil
	}

	cli, err := t.dockerClientFactory.CreateClient(t.endpoint, r.Header.Get(portainer.PortainerAgentTargetHeader), nil)
	if err != nil {
		return nil, err
	}
	defer cli.Close()
	var daemonID string
	var hold *runtimepolicy.Admission
	if hasGates || unconfigured {
		info, err := cli.Info(r.Context())
		if err != nil {
			return nil, err
		}
		daemonID = info.ID
		if daemonID == "" {
			return nil, errors.New("unable to identify Docker host for update")
		}
		limited := runtimepolicy.HasHostLimits(daemonID)
		if unconfigured && !limited {
			return nil, nil
		}
		if limited {
			hold, err = runtimepolicy.BeginUpdate(r.Context(), daemonID)
			if err != nil {
				return nil, err
			}
		}
	}
	// Keep the lock through the Docker response only for a protected
	// update. Release on any validation failure or unchanged passthrough.
	defer func() {
		if hold != nil {
			hold.Close()
		}
	}()
	current, err := cli.ContainerInspect(r.Context(), id)
	if err != nil {
		return nil, err
	}
	limited, err := runtimepolicy.CheckHostUpdate(daemonID, current, &u)
	if err != nil || !limited {
		return nil, err
	}
	for key, amount := range resourceFields {
		if *amount != 0 {
			if err := fields.set(key, *amount); err != nil {
				return nil, err
			}
		}
	}
	if err := fields.write(r); err != nil {
		return nil, err
	}
	admission := hold
	hold = nil
	return admission, nil
}
