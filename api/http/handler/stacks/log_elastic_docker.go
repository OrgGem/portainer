package stacks

import (
	"archive/tar"
	"bytes"
	"context"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
	"github.com/google/uuid"
	"github.com/portainer/portainer/api/stacks/logexport"
	"github.com/segmentio/encoding/json"
)

// The uploaded file lives in the isolated helper until Docker removes it.
// Publish a complete, private file in the config volume without replacing
// an existing key or following a symlink (including links to directories).
const installElasticKey = `umask 077
tmp=$(mktemp /config/.elastic-XXXXXXXX)
trap 'rm -f "$tmp"' EXIT
cat "$2" > "$tmp"
ln -T "$tmp" "$1"`

func writeElasticKey(ctx context.Context, d *client.Client, reg collectorRegistration, id, key string) error {
	keyID, err := uuid.Parse(id)
	if err != nil || keyID.Version() != 4 || keyID.Variant() != uuid.RFC4122 || keyID.String() != id || reg.Volume == "" {
		return logexport.ErrInvalid
	}
	dest := "/config/elastic-" + id + ".json"
	tmp := ".elastic-" + uuid.NewString()
	cmd := []string{`rm -f "$1"`, "sh", dest}
	if key != "" {
		cmd = []string{installElasticKey, "sh", dest, "/" + tmp}
	}
	img := collectorHelperImage(reg)
	if img == "" {
		return logexport.ErrInvalid
	}
	helper, cleanup, err := newCollectorHelper(ctx, d, &container.Config{
		Image: img, Entrypoint: []string{"/bin/sh", "-ec"}, Cmd: cmd,
	}, collectorMount(reg, false, false))
	if err != nil {
		return err
	}
	defer cleanup()
	if key != "" {
		// Pass credentials only as file contents, never in a command, label
		// or environment variable visible through Docker inspect or events.
		body, err := json.Marshal(map[string]string{"key": key})
		if err != nil {
			return err
		}
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		if err := tw.WriteHeader(&tar.Header{Name: tmp, Mode: 0600, Size: int64(len(body))}); err != nil {
			return err
		}
		if _, err := tw.Write(body); err != nil {
			return err
		}
		if err := tw.Close(); err != nil {
			return err
		}
		if err := d.CopyToContainer(ctx, helper, "/", &buf, container.CopyToContainerOptions{}); err != nil {
			return err
		}
	}
	return runCollectorHelper(ctx, d, helper, nil)
}

// Validate from the managed Vector container so DNS, trust roots, and credentials
// match the actual sink even for Agent environments. CheckConfig contains only
// a secret reference. Keep the URL out of Docker command events, suppress all
// diagnostics and use a detached exec so the Agent needs no upgraded connection.
func checkElasticConnection(ctx context.Context, d *client.Client, reg collectorRegistration, target logexport.ElasticTarget) error {
	config, err := target.CheckConfig()
	if err != nil {
		return err
	}
	const script = `printf '%s' "$PORTAINER_ES_CHECK_CONFIG" | vector validate --config-json /dev/stdin >/dev/null 2>&1`
	code, err := collectorExec(ctx, d, reg.ContainerID, container.ExecOptions{
		Cmd: []string{"/bin/sh", "-ec", script},
		Env: []string{"PORTAINER_ES_CHECK_CONFIG=" + string(config)},
	})
	if err != nil {
		return err
	}
	if code != 0 {
		return logexport.ErrInvalid
	}
	return nil
}

// A detached exec works over the standard Agent proxy. Only trust a result
// for this exec and the exact container ID, and never return process output.
func collectorExec(ctx context.Context, d *client.Client, id string, options container.ExecOptions) (int, error) {
	exec, err := d.ContainerExecCreate(ctx, id, options)
	if err != nil {
		return -1, err
	}
	if exec.ID == "" {
		return -1, logexport.ErrInvalid
	}
	if err := d.ContainerExecStart(ctx, exec.ID, container.ExecStartOptions{Detach: true}); err != nil {
		return -1, err
	}
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		status, err := d.ContainerExecInspect(ctx, exec.ID)
		if err != nil {
			return -1, err
		}
		if status.ContainerID != id || status.ExecID != exec.ID {
			return -1, logexport.ErrInvalid
		}
		if !status.Running {
			return status.ExitCode, nil
		}
		select {
		case <-ctx.Done():
			return -1, ctx.Err()
		case <-ticker.C:
		}
	}
}
