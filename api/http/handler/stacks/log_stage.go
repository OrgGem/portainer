package stacks

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/containerd/errdefs"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/client"
	"github.com/portainer/portainer/api/stacks/logexport"
	"github.com/rs/zerolog/log"
)

// Helpers have no socket, network or access to exported logs. The main Vector
// process only ever mounts /config read-only, including on rootless Docker.
func newCollectorHelper(ctx context.Context, d *client.Client, conf *container.Config, mounts ...mount.Mount) (string, func(), error) {
	img := resolveCollectorImage(conf.Image)
	if !validCollectorImage(img) {
		return "", nil, logexport.ErrInvalid
	}
	conf.Image = img
	conf.Labels = map[string]string{
		"io.portainer.log-export.exclude": "true",
		"io.portainer.log-export.helper":  "true",
	}
	v, err := d.ContainerCreate(ctx, conf, &container.HostConfig{
		NetworkMode: "none", CapDrop: []string{"ALL"}, SecurityOpt: []string{"no-new-privileges:true"}, Mounts: mounts,
	}, nil, nil, "")
	if err != nil {
		return "", nil, err
	}
	return v.ID, func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := d.ContainerRemove(cleanup, v.ID, container.RemoveOptions{Force: true, RemoveVolumes: true}); err != nil && !errdefs.IsNotFound(err) {
			log.Warn().Str("helper", v.ID).Msg("Failed to remove temporary Vector helper")
		}
	}, nil
}

func collectorHelperImage(reg collectorRegistration) string {
	if reg.External != nil {
		return reg.External.ImageID
	}
	return resolveCollectorImage(reg.InstalledImage)
}

// Reuse only the actual mounts of the inspected container. Never derive
// external volume names from the archive ID or an untrusted request.
func collectorMount(reg collectorRegistration, data, readOnly bool) mount.Mount {
	m := mount.Mount{Type: mount.TypeVolume, Source: reg.Volume + "-config", Target: "/config", ReadOnly: readOnly}
	if data {
		m.Source = reg.Volume + "-data"
		m.Target = "/var/lib/vector"
	}
	if reg.External != nil {
		source := reg.External.Config
		if data {
			source = reg.External.Data
		}
		m.Type, m.Source = mount.Type(source.Type), source.Source
	}
	if m.Type == mount.TypeVolume {
		m.VolumeOptions = &mount.VolumeOptions{NoCopy: true}
	}
	return m
}

const probeScript = `result=$(vector vrl -q -i /expressions.json '` + logexport.RegexProbe + `' 2>/dev/null)
case "$result" in
  0) ;;
  *[!0-9]*|'') exit 1 ;;
  *) echo "$result"; exit 42 ;;
esac
`

// Scratch files live in the disposable helper, never in the shared mount.
// Replace the reserved file atomically and fail closed on an operator edit.
const promoteScript = `vector validate --no-environment /candidate.json >/dev/null 2>&1
umask 077
tmp=$(mktemp /config/.portainer-XXXXXXXX)
trap 'rm -f "$tmp"' EXIT
cat /candidate.json > "$tmp"
if [ -n "$1" ]; then
    test -f /config/managed.json && test ! -L /config/managed.json || exit 43
    current=$(sha256sum /config/managed.json)
    test "${current%% *}" = "$1" || test "${current%% *}" = "$2" || test "${current%% *}" = "$3" || exit 43
fi
mv -fT "$tmp" /config/managed.json`

// Only the private ACK volume is writable here. Trim before the next
// activation, after recording the previous counter. Truncating in place keeps
// any still-open append descriptor attached to the correct file.
func trimAcknowledgements(ctx context.Context, d *client.Client, reg collectorRegistration) error {
	const script = `test ! -L "$1" && test -f "$1" && : > "$1"`
	id, cleanup, err := newCollectorHelper(ctx, d, &container.Config{Image: collectorHelperImage(reg),
		Entrypoint: []string{"/bin/sh", "-ec"}, Cmd: []string{script, "sh", logexport.AckFile},
	}, collectorMount(reg, true, false))
	if err != nil {
		return err
	}
	defer cleanup()
	return runCollectorHelper(ctx, d, id, nil)
}

func writeCollectorConfig(ctx context.Context, d *client.Client, volume string, config []byte, rules []logexport.Rule) error {
	return writeImageConfig(ctx, d, volume, collectorImage, config, rules)
}
func writeImageConfig(ctx context.Context, d *client.Client, volume, image string, config []byte, rules []logexport.Rule) error {
	return stageCollector(ctx, d, collectorRegistration{Volume: volume, InstalledImage: image}, config, rules)
}

func stageCollector(ctx context.Context, d *client.Client, reg collectorRegistration, config []byte, rules []logexport.Rule) error {
	img := collectorHelperImage(reg)
	if !validCollectorImage(img) {
		return logexport.ErrInvalid
	}
	expressions, where, err := logexport.RegexInputs(rules)
	if err != nil {
		return err
	}
	script := probeScript
	files := map[string][]byte{"expressions.json": expressions}
	if config != nil {
		files["candidate.json"] = config
		script += promoteScript
	}
	fileSHA, attempt := "", ""
	if reg.External != nil {
		if !externalDigest.MatchString(reg.FileSHA) {
			return logexport.ErrInvalid
		}
		fileSHA, attempt = reg.FileSHA, reg.AttemptSHA
	}
	id, cleanup, err := newCollectorHelper(ctx, d, &container.Config{Image: img, Entrypoint: []string{"/bin/sh", "-ec"}, Cmd: []string{script, "sh", fileSHA, attempt, reg.ExternalStagedSHA}},
		collectorMount(reg, false, config == nil))
	if err != nil {
		return err
	}
	defer cleanup()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0600, Size: int64(len(body))}); err != nil {
			return err
		}
		if _, err := tw.Write(body); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	if err := d.CopyToContainer(ctx, id, "/", &buf, container.CopyToContainerOptions{}); err != nil {
		return err
	}
	return runCollectorHelper(ctx, d, id, where)
}

func runCollectorHelper(ctx context.Context, d *client.Client, id string, where []string) error {
	if err := d.ContainerStart(ctx, id, container.StartOptions{}); err != nil {
		return err
	}
	done, failed := d.ContainerWait(ctx, id, container.WaitConditionNotRunning)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-failed:
		if err == nil {
			return logexport.ErrInvalid
		}
		return err
	case result, ok := <-done:
		if ok && result.StatusCode == 43 {
			return fmt.Errorf("%w: external managed.json changed. Restore the last verified file before syncing", logexport.ErrInvalid)
		}
		if ok && result.StatusCode == 42 {
			r, err := d.ContainerLogs(ctx, id, container.LogsOptions{ShowStdout: true, Tail: "1"})
			if err == nil {
				defer func() { _ = r.Close() }()
				var index int
				if _, err := io.CopyN(io.Discard, r, 8); err == nil {
					if _, err := fmt.Fscan(io.LimitReader(r, 8), &index); err == nil && index > 0 && index <= len(where) {
						return fmt.Errorf("%w: Vector rejected regex at %s", logexport.ErrInvalid, where[index-1])
					}
				}
			}
		}
		if !ok || result.StatusCode != 0 || result.Error != nil {
			return logexport.ErrInvalid
		}
		return nil
	}
}

// CopyFromContainer on a socket-mounted collector fails on rootless Docker.
// This reader never starts and can only see read-only volumes.
type collectorReader struct {
	client *client.Client
	trim   bool
	id     string
}

func openReader(ctx context.Context, d *client.Client, reg collectorRegistration) (collectorReader, func(), error) {
	id, cleanup, err := newCollectorHelper(ctx, d, &container.Config{Image: collectorHelperImage(reg), Cmd: []string{"--version"}},
		collectorMount(reg, false, true), collectorMount(reg, true, true))
	return collectorReader{client: d, id: id}, cleanup, err
}

func (r *collectorReader) read(ctx context.Context, path string) ([]byte, error) {
	stream, _, err := r.client.CopyFromContainer(ctx, r.id, path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = stream.Close() }()
	tr := tar.NewReader(stream)
	hdr, err := tr.Next()
	if err != nil {
		return nil, err
	}
	if hdr.Typeflag != tar.TypeReg {
		return nil, errors.New("invalid collector file")
	}
	if hdr.Size > 2<<20 {
		if path == logexport.AckFile {
			r.trim = true
		}
		return nil, errors.New("invalid collector file")
	}
	if path == logexport.AckFile && hdr.Size > 4096 {
		r.trim = hdr.Size > 64<<10
		if _, err = io.CopyN(io.Discard, tr, hdr.Size-4096); err != nil {
			return nil, err
		}
	}
	return io.ReadAll(tr)
}
