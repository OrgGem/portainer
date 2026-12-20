package stacks

import (
	"archive/tar"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"io/fs"
	"net"
	"net/http"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	portainer "github.com/portainer/portainer/api"
	dc "github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/api/stacks/logexport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func dockerArchiveTar(t *testing.T, entries ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, name := range entries {
		h := tar.Header{Name: name, Typeflag: tar.TypeReg, Size: 4}
		if strings.HasSuffix(name, "/") {
			h.Typeflag, h.Size = tar.TypeDir, 0
		}
		if strings.HasSuffix(name, ".link") {
			h.Typeflag, h.Size, h.Linkname = tar.TypeSymlink, 0, "/outside"
		}
		require.NoError(t, tw.WriteHeader(&h))
		if h.Size > 0 {
			_, err := tw.Write([]byte("row\n"))
			require.NoError(t, err)
		}
	}
	require.NoError(t, tw.Close())
	return buf.Bytes()
}

func TestDockerArchiveStream(t *testing.T) {
	day := time.Date(2025, 9, 7, 0, 0, 0, 0, time.UTC)
	replay := "11.replay-" + strings.Repeat("a", 64) + ".tsv"
	stream := dockerArchiveTar(t, "07/", "07/11.tsv", "07/"+replay)
	var names []string
	reader := archiveDockerReader{remaining: int64(len(stream)), entries: 3, visit: func(date time.Time, name string, size int64, src io.Reader) error {
		require.Equal(t, day, date)
		require.EqualValues(t, 4, size)
		names = append(names, name)
		// A visitor can skip bytes for hours outside the query.
		return nil
	}}
	require.NoError(t, reader.consume(t.Context(), day, "", bytes.NewReader(stream)))
	require.Equal(t, []string{"11.tsv", replay}, names)
	require.Zero(t, reader.remaining)
	require.Zero(t, reader.entries)
	reader.visit = func(_ time.Time, _ string, _ int64, _ io.Reader) error { return nil }
	for _, n := range []int{0, 1024, 1026, len(stream) - 1} {
		reader.remaining, reader.entries = int64(n), 3
		require.ErrorIs(t, reader.consume(t.Context(), day, "", bytes.NewReader(stream)), errArchiveLimit)
	}
	reader.remaining, reader.entries = 1<<20, 2
	require.ErrorIs(t, reader.consume(t.Context(), day, "", bytes.NewReader(stream)), errArchiveLimit)
	reader.remaining, reader.entries = 1<<20, 100
	for _, name := range []string{"07/11.link", "07/../11.tsv", "07/./11.tsv", "07/a/11.tsv", "08/11.tsv", "07/sub/", "11.tsv"} {
		require.ErrorIs(t, reader.consume(t.Context(), day, "", bytes.NewReader(dockerArchiveTar(t, name))), errArchiveStream, name)
	}
	for _, raw := range [][]byte{nil, stream[:900], stream[:len(stream)-512], dockerArchiveTar(t, "12.tsv"), dockerArchiveTar(t, "11.tsv", "11.tsv")} {
		require.ErrorIs(t, reader.consume(t.Context(), day, "11.tsv", bytes.NewReader(raw)), errArchiveStream)
	}
	require.ErrorIs(t, reader.consume(t.Context(), day, "", bytes.NewReader(stream[:len(stream)-512])), errArchiveStream)
}

func TestDockerArchiveOverBudgetKeepsPrefix(t *testing.T) {
	var data []byte
	reader := archiveDockerReader{remaining: 512 + 3, entries: 1, visit: func(_ time.Time, name string, size int64, src io.Reader) error {
		require.EqualValues(t, 3, size)
		var err error
		data, err = io.ReadAll(src)
		return err
	}}
	stream := dockerArchiveTar(t, "09.jsonl")
	err := reader.consume(t.Context(), time.Now(), "09.jsonl", bytes.NewReader(stream))
	require.ErrorIs(t, err, errArchiveLimit)
	require.Equal(t, []byte("row"), data)
}

func TestExternalArchiveRejectsInconsistentSource(t *testing.T) {
	reg := collectorRegistration{Volume: "archive", External: &logexport.ExternalCollector{}}
	for _, candidate := range []logexport.ExternalMount{
		{Type: "volume", Source: "other"},
		{Type: "tmpfs", Source: "archive"},
		{Type: "bind"}, {Type: "bind", Source: "/"},
		{Type: "bind", Source: "relative"}, {Type: "bind", Source: "/srv/db/../logs"},
	} {
		reg.External.Exports = candidate
		_, err := archiveReaderMount(reg)
		require.ErrorIs(t, err, errArchiveMount, "%+v", candidate)
	}
	reg.External.Exports = logexport.ExternalMount{Type: "volume", Source: reg.Volume}
	reg.LocalExportRoot = "/srv/legacy"
	_, err := archiveReaderMount(reg)
	require.ErrorIs(t, err, errArchiveMount)
}

func TestReadManagedArchive(t *testing.T) {
	const dir = "env-1/host-test/stack-42/logs/db/rule-abc/v1"
	const imageID = "sha256:1221314165909552188220712029421345678901234567890123456789012345"
	for _, scenario := range []string{"volume", "plain", "bind", "external bind", "external volume", "external drift", "stale host", "wrong owner", "missing volume", "wrong volume", "symlink", "unreadable", "missing", "limit"} {
		t.Run(scenario, func(t *testing.T) {
			socket := filepath.Join(t.TempDir(), "daemon.sock")
			listener, err := net.Listen("unix", socket)
			require.NoError(t, err)
			reg := collectorRegistration{HostID: "engine", ContainerID: "vector", Volume: "logs"}
			archive := container.MountPoint{Destination: "/exports", Type: mount.TypeVolume, Name: reg.Volume, RW: true}
			if scenario == "bind" {
				reg.LocalExportRoot = "/srv/archive"
				archive.Type, archive.Source, archive.Name = mount.TypeBind, reg.LocalExportRoot, ""
			}
			inspected := container.InspectResponse{
				ContainerJSONBase: &container.ContainerJSONBase{ID: reg.ContainerID, Name: "/" + collectorName, Image: imageID, State: &container.State{}},
				Config:            &container.Config{Image: collectorImage, Labels: map[string]string{collectorLabel: "1"}},
				Mounts:            []container.MountPoint{archive, {Destination: "/config", Name: "logs-config"}, {Destination: "/var/lib/vector", Name: "logs-data", RW: true}},
			}
			if strings.HasPrefix(scenario, "external ") {
				reg.ContainerID, reg.InstalledImage = strings.Repeat("a", 64), "custom-vector:local"
				inspected.ID, inspected.Name = reg.ContainerID, "/agent-vector"
				inspected.HostConfig = &container.HostConfig{}
				inspected.Config = &container.Config{Image: reg.InstalledImage}
				inspected.Mounts[1].Type, inspected.Mounts[2].Type = mount.TypeVolume, mount.TypeVolume
				inspected.Mounts = append(inspected.Mounts, container.MountPoint{Type: mount.TypeBind, Source: "/var/run/docker.sock", Destination: "/var/run/docker.sock"})
				if scenario == "external bind" {
					reg.Volume = "external-abc"
					inspected.Mounts[0] = container.MountPoint{Type: mount.TypeBind, Source: "/srv/archive", Destination: "/exports", RW: true}
				}
				reg.External, err = inspectExternal(inspected, "Agent", false, 1)
				require.NoError(t, err)
				if scenario == "external drift" {
					inspected.Mounts[0].Name = "other"
				}
			}
			if scenario == "wrong owner" {
				inspected.Config.Labels[collectorLabel] = "2"
			}
			if scenario == "stale host" {
				reg.HostID = "old"
			}
			codec, file := "JSONL", "00.jsonl"
			if scenario == "plain" {
				codec, file = "LOG", "00.log"
			}
			tarFile := dockerArchiveTar(t, file)
			tarDay := dockerArchiveTar(t, "01/", "01/"+file)
			var created, removed, reads atomic.Int32
			server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("API-Version", "1.45")
				w.Header().Set("Content-Type", "application/json")
				endpoint := r.URL.Path
				switch {
				case strings.HasSuffix(endpoint, "/_ping"):
					_, _ = io.WriteString(w, "OK")
				case strings.HasSuffix(endpoint, "/info"):
					_, _ = io.WriteString(w, `{"ID":"engine","OSType":"linux","Swarm":{"LocalNodeState":"inactive"}}`)
				case strings.HasSuffix(endpoint, "/containers/"+reg.ContainerID+"/json"):
					_ = json.NewEncoder(w).Encode(inspected)
				case strings.HasSuffix(endpoint, "/volumes/logs"):
					assert.NotEqual(t, mount.TypeBind, inspected.Mounts[0].Type)
					if scenario == "missing volume" {
						w.WriteHeader(http.StatusNotFound)
						return
					}
					if scenario == "wrong volume" {
						_, _ = io.WriteString(w, `{"Name":"another"}`)
						return
					}
					_, _ = io.WriteString(w, `{"Name":"logs"}`)
				case strings.HasSuffix(endpoint, "/containers/create"):
					created.Add(1)
					var conf container.CreateRequest
					assert.NoError(t, json.NewDecoder(r.Body).Decode(&conf))
					assert.Equal(t, imageID, conf.Image)
					assert.Equal(t, "none", string(conf.HostConfig.NetworkMode))
					assert.Equal(t, "true", conf.Labels["io.portainer.log-export.exclude"])
					if assert.Len(t, conf.HostConfig.Mounts, 1) {
						m := conf.HostConfig.Mounts[0]
						assert.True(t, m.ReadOnly)
						assert.Equal(t, "/archive", m.Target)
						if inspected.Mounts[0].Type == mount.TypeBind {
							assert.Equal(t, mount.TypeBind, m.Type)
							assert.Equal(t, "/srv/archive", m.Source)
						} else {
							assert.Equal(t, mount.TypeVolume, m.Type)
							assert.Equal(t, "logs", m.Source)
							assert.True(t, m.VolumeOptions.NoCopy)
						}
					}
					_, _ = io.WriteString(w, `{"Id":"reader"}`)
				case strings.HasSuffix(endpoint, "/containers/reader/archive"):
					location := r.URL.Query().Get("path")
					stat := container.PathStat{Name: path.Base(location), Mode: fs.ModeDir}
					if scenario == "symlink" && location == "/archive/env-1/host-test" {
						stat.Mode = fs.ModeSymlink
					}
					if strings.HasSuffix(location, path.Ext(file)) {
						stat.Mode = 0600
					}
					raw, _ := json.Marshal(stat)
					w.Header().Set("X-Docker-Container-Path-Stat", base64.StdEncoding.EncodeToString(raw))
					if r.Method == http.MethodHead {
						return
					}
					reads.Add(1)
					if scenario == "unreadable" {
						w.WriteHeader(http.StatusInternalServerError)
						return
					}
					if scenario == "missing" || strings.Contains(location, "/2024/12/") {
						w.WriteHeader(http.StatusNotFound)
						return
					}
					if scenario == "bind" {
						assert.Equal(t, "/archive/"+dir+"/2025/01/01", location)
						_, _ = w.Write(tarDay)
					} else {
						assert.Equal(t, "/archive/"+dir+"/2025/01/01/"+file, location)
						_, _ = w.Write(tarFile)
					}
				case strings.HasSuffix(endpoint, "/containers/reader") && r.Method == http.MethodDelete:
					removed.Add(1)
					w.WriteHeader(http.StatusNoContent)
				default:
					t.Errorf("unexpected Docker operation %s %s", r.Method, endpoint)
					w.WriteHeader(http.StatusBadRequest)
				}
			})}
			go server.Serve(listener)
			defer server.Close()
			h := Handler{DockerClientFactory: dc.NewClientFactory(nil, nil)}
			ep := &portainer.Endpoint{ID: 1, Type: portainer.DockerEnvironment, URL: "unix://" + socket}
			day := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
			count := 0
			from := day.Add(-time.Minute).In(time.FixedZone("UTC+7", 7*60*60))
			err = h.readManagedArchive(t.Context(), ep, reg, dir, codec, from, day.Add(time.Hour), func(d time.Time, name string, size int64, src io.Reader) error {
				count++
				require.EqualValues(t, 1, reads.Load(), "newest UTC day first")
				require.Equal(t, day, d)
				require.Equal(t, file, name)
				if scenario == "limit" {
					return errArchiveLimit
				}
				b, err := io.ReadAll(src)
				require.NoError(t, err)
				require.Equal(t, "row\n", string(b))
				return nil
			})
			require.Equal(t, created.Load(), removed.Load(), "temporary reader cleanup")
			switch scenario {
			case "volume", "bind", "plain", "external bind", "external volume":
				require.NoError(t, err)
				require.EqualValues(t, 2, reads.Load())
				require.Equal(t, 1, count)
			case "missing":
				require.NoError(t, err)
				require.Zero(t, count)
				require.EqualValues(t, 2, reads.Load())
			case "limit":
				require.ErrorIs(t, err, errArchiveLimit)
			case "unreadable":
				require.ErrorIs(t, err, errArchiveStream)
			case "symlink":
				require.ErrorIs(t, err, errArchiveMount)
				require.Zero(t, reads.Load())
				require.EqualValues(t, 1, created.Load())
			default:
				require.ErrorIs(t, err, errArchiveMount)
				require.Zero(t, created.Load())
			}
		})
	}
}
