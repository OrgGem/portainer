package stacks

import (
	"archive/tar"
	"context"
	"errors"
	"io"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/client"
	portainer "github.com/portainer/portainer/api"
)

var (
	errArchiveLimit  = errors.New("archive scan limit reached")
	errArchiveMount  = errors.New("cannot verify the registered Vector archive")
	errArchiveStream = errors.New("invalid Docker archive")
)

type archiveDockerReader struct {
	d         *client.Client
	id        string
	remaining int64
	entries   int
	visit     func(time.Time, string, int64, io.Reader) error
}

// Both the archive viewer and the daily worker read the exact /exports mount
// verified by ownsCollector. For an external bind, Volume identifies the
// archive in the daily manifest and is not a Docker volume name.
func archiveReaderMount(reg collectorRegistration) (mount.Mount, error) {
	if reg.Volume == "" || reg.ReturnAt != 0 {
		return mount.Mount{}, errArchiveMount
	}
	bind := reg.LocalExportRoot
	if ext := reg.External; ext != nil {
		if bind != "" || ext.Exports.Source == "" {
			return mount.Mount{}, errArchiveMount
		}
		switch mount.Type(ext.Exports.Type) {
		case mount.TypeVolume:
			if ext.Exports.Source != reg.Volume {
				return mount.Mount{}, errArchiveMount
			}
		case mount.TypeBind:
			bind = ext.Exports.Source
		default:
			return mount.Mount{}, errArchiveMount
		}
	}
	if bind != "" {
		if !path.IsAbs(bind) || path.Clean(bind) != bind || bind == "/" {
			return mount.Mount{}, errArchiveMount
		}
		return mount.Mount{Type: mount.TypeBind, Source: bind, Target: "/archive", ReadOnly: true}, nil
	}
	return mount.Mount{Type: mount.TypeVolume, Source: reg.Volume, Target: "/archive", ReadOnly: true, VolumeOptions: &mount.VolumeOptions{NoCopy: true}}, nil
}

// Never let Docker silently create a missing named volume for a reader.
func archiveVolumeAvailable(ctx context.Context, d *client.Client, archive mount.Mount) bool {
	if archive.Type == mount.TypeBind {
		return true
	}
	volume, err := d.VolumeInspect(ctx, archive.Source)
	return err == nil && volume.Name == archive.Source
}

// Copying from the live collector can fail on rootless Docker due to the
// socket mount. Use the exact installed image, with only the archive attached.
// The temporary reader is never started and works while Vector is stopped.
func (h *Handler) readManagedArchive(ctx context.Context, ep *portainer.Endpoint, reg collectorRegistration, dir, codec string, from, until time.Time, visit func(time.Time, string, int64, io.Reader) error) error {
	if !logEnvironmentSupported(ep) || ep.Type == portainer.EdgeAgentOnDockerEnvironment || h.DockerClientFactory == nil ||
		reg.HostID == "" || reg.ContainerID == "" || reg.Volume == "" || reg.ImageChange != nil ||
		!slices.Contains([]string{"JSONL", "CSV", "TSV", "LOG"}, codec) || !fs.ValidPath(dir) || !strings.HasPrefix(dir, "env-"+strconv.Itoa(int(ep.ID))+"/host-") || !from.Before(until) {
		return errArchiveMount
	}
	timeout := 14 * time.Second
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	d, err := h.DockerClientFactory.CreateClient(ep, "", &timeout)
	if err != nil {
		return errArchiveMount
	}
	defer d.Close()
	info, err := d.Info(ctx)
	if err != nil || info.ID != reg.HostID || info.OSType != "linux" || info.Swarm.LocalNodeState != "inactive" {
		return errArchiveMount
	}
	v, err := d.ContainerInspect(ctx, reg.ContainerID)
	if err != nil || !ownsCollector(v, reg, ep.ID) || !validCollectorImage(v.Image) {
		return errArchiveMount
	}
	archive, err := archiveReaderMount(reg)
	if err != nil || !archiveVolumeAvailable(ctx, d, archive) {
		return errArchiveMount
	}
	id, cleanup, err := newCollectorHelper(ctx, d, &container.Config{Image: v.Image, Cmd: []string{"--version"}}, archive)
	if err != nil {
		return errArchiveMount
	}
	defer cleanup()
	reader := archiveDockerReader{d: d, id: id, remaining: 128 << 20, entries: 2048, visit: visit}
	err = reader.scan(ctx, dir, strings.ToLower(codec), from, until, reg.LocalExportRoot != "")
	// An absent hour and a deleted helper both return 404. Never report an
	// empty archive if the mount disappeared during the request.
	if err == nil {
		_, err = reader.directories(ctx, "", "archive")
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// Docker lstat only identifies a link in the final component. Check each
// ancestor explicitly so a link cannot redirect a query to a different rule.
func (r *archiveDockerReader) directories(ctx context.Context, root, relative string) (bool, error) {
	for component := range strings.SplitSeq(relative, "/") {
		root += "/" + component
		stat, err := r.d.ContainerStatPath(ctx, r.id, root)
		if errdefs.IsNotFound(err) && root != "/archive" {
			return false, nil
		}
		if err != nil || !stat.Mode.IsDir() || stat.Name != component || stat.LinkTarget != "" {
			return false, errArchiveMount
		}
	}
	return true, nil
}

func (r *archiveDockerReader) scan(ctx context.Context, dir, ext string, from, until time.Time, replay bool) error {
	exists, err := r.directories(ctx, "", "archive/"+dir)
	if err != nil || !exists {
		return err
	}
	root := "/archive/" + dir
	first := from.UTC().Truncate(time.Hour)
	last := until.UTC().Add(-time.Nanosecond).Truncate(time.Hour)
	firstDay := first.Truncate(24 * time.Hour)
	month := ""
	for day := last.Truncate(24 * time.Hour); !day.Before(firstDay); day = day.AddDate(0, 0, -1) {
		if m := day.Format("2006/01"); m != month {
			month = m
			exists, err = r.directories(ctx, root, month)
			if err != nil {
				return err
			}
		}
		if !exists {
			continue
		}
		dir := root + "/" + day.Format("2006/01/02")
		// Ordinary Vector exports contain only the hourly files. Avoid
		// transferring an entire busy day for a narrow query. Handoffs
		// can add replay files, whose names can only be found by listing.
		end := day.Add(23 * time.Hour)
		if replay || !first.After(day) && !last.Before(end) {
			if err := r.read(ctx, day, dir, ""); err != nil {
				return err
			}
			continue
		}
		if ok, err := r.directories(ctx, root+"/"+month, day.Format("02")); err != nil {
			return err
		} else if !ok {
			continue
		}
		for hour := end; !hour.Before(day) && !hour.Before(first); hour = hour.Add(-time.Hour) {
			if hour.After(last) {
				continue
			}
			name := hour.Format("15") + "." + ext
			if err := r.read(ctx, day, dir+"/"+name, name); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}

func (r *archiveDockerReader) read(ctx context.Context, day time.Time, location, file string) error {
	stream, stat, err := r.d.CopyFromContainer(ctx, r.id, location)
	if errdefs.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return errArchiveStream
	}
	defer stream.Close()
	if stat.LinkTarget != "" || stat.Name != path.Base(location) || (file == "" && !stat.Mode.IsDir()) || (file != "" && !stat.Mode.IsRegular()) {
		return errArchiveMount
	}
	return r.consume(ctx, day, file, stream)
}

// Charge the shared budget for tar framing and skipped files too. Never
// extract paths, follow links or recursively search subdirectories.
func (r *archiveDockerReader) consume(ctx context.Context, day time.Time, file string, stream io.Reader) error {
	wire := &io.LimitedReader{R: stream, N: r.remaining + 1}
	defer func() { r.remaining = wire.N - 1 }()
	tr := tar.NewReader(wire)
	base := day.Format("02")
	seen := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		before := wire.N
		hdr, err := tr.Next()
		if wire.N < 1 {
			return errArchiveLimit
		}
		// Docker always writes two terminating blocks. A clean EOF
		// between entries is otherwise accepted by archive/tar.
		if err == io.EOF && seen && before-wire.N >= 1024 {
			return nil
		}
		if err != nil {
			return errArchiveStream
		}
		if r.entries <= 0 {
			return errArchiveLimit
		}
		r.entries--
		name := hdr.Name
		if file != "" {
			if seen || name != file {
				return errArchiveStream
			}
		} else if !seen && hdr.Typeflag == tar.TypeDir && strings.TrimSuffix(name, "/") == base {
			seen = true
			continue
		} else {
			var ok bool
			name, ok = strings.CutPrefix(name, base+"/")
			if !ok {
				return errArchiveStream
			}
		}
		if hdr.Typeflag != tar.TypeReg || !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "/\\") || hdr.Linkname != "" {
			return errArchiveStream
		}
		seen = true
		// A single busy hour can exceed the entire wire budget. Let the
		// visitor keep complete records from the prefix in that case.
		n := min(hdr.Size, wire.N-1)
		if err := r.visit(day, name, n, io.LimitReader(tr, n)); err != nil {
			return err
		}
		if n < hdr.Size {
			return errArchiveLimit
		}
		if _, err := io.Copy(io.Discard, tr); err != nil {
			return errArchiveStream
		}
	}
}
