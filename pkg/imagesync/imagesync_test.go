package imagesync

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/portainer/portainer/api/logs"
	"github.com/portainer/portainer/pkg/fips"

	"github.com/segmentio/encoding/json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	tag       = "app:1"
	baseLayer = "blobs/sha256/aaa"
	appLayer  = "blobs/sha256/bbb"
)

func archive(t *testing.T) []byte {
	t.Helper()
	var out bytes.Buffer
	w := tar.NewWriter(&out)
	add := func(name, data string) {
		require.NoError(t, w.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg}))
		_, err := w.Write([]byte(data))
		require.NoError(t, err)
	}
	add(baseLayer, strings.Repeat("a", 5000))
	add(appLayer, strings.Repeat("b", 700))
	add("index.json", `{"manifests":[{"annotations":{"io.containerd.image.name":"docker.io/library/app:1","org.opencontainers.image.ref.name":"1"}},
		{"annotations":{"io.containerd.image.name":"docker.io/library/nginx:latest","org.opencontainers.image.ref.name":"latest"}}]}`)
	add("manifest.json", `[{"Config":"blobs/sha256/ccc","RepoTags":["app:1","nginx:latest"],"Layers":["`+baseLayer+`","`+appLayer+`"]}]`)
	add("repositories", `{"nginx":{"latest":"x"}}`)
	require.NoError(t, w.Close())
	return out.Bytes()
}

func entries(t *testing.T, data []byte) map[string]string {
	t.Helper()
	found := map[string]string{}
	r := tar.NewReader(bytes.NewReader(data))
	for {
		header, err := r.Next()
		if errors.Is(err, io.EOF) {
			return found
		}
		require.NoError(t, err)
		body, err := io.ReadAll(r)
		require.NoError(t, err)
		found[header.Name] = string(body)
	}
}

func testImage() Image {
	image := Image{ID: "sha256:1", Os: "linux", Architecture: "amd64", Created: "now", Config: json.RawMessage(`{"Cmd":["x"],"Env":null}`)}
	image.RootFS.Layers = []string{"sha256:aaa", "sha256:bbb"}
	return image
}

// daemon is the part of a Docker daemon that a transfer uses.
type daemon struct {
	t      *testing.T
	driver string
	image  Image
	export []byte
	// hold delays a load until it is closed.
	hold   chan struct{}
	mu     sync.Mutex
	loaded []byte
}

func newDaemon(t *testing.T, driver string) *daemon {
	t.Helper()
	return &daemon{t: t, driver: driver, image: testImage(), export: archive(t)}
}

func (d *daemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/info":
		_ = json.NewEncoder(w).Encode(map[string]any{"Architecture": "x86_64", "DriverStatus": [][2]string{{"driver-type", d.driver}}})
	case r.URL.Path == "/images/get":
		_, _ = w.Write(d.export)
	case r.URL.Path == "/images/load":
		if d.hold != nil {
			select {
			case <-d.hold:
			case <-r.Context().Done():
			}
		}
		data, err := io.ReadAll(r.Body)
		assert.NoError(d.t, err)
		d.mu.Lock()
		d.loaded = data
		d.mu.Unlock()
		_, _ = w.Write([]byte(`{"stream":"Loaded image"}`))
	case strings.HasSuffix(r.URL.Path, "/json"):
		_ = json.NewEncoder(w).Encode(d.image)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func engine(t *testing.T, handler http.Handler) *Engine {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return &Engine{Client: server.Client(), Base: server.URL, Local: true}
}

// agent serves a node the way the Agent does, over TLS.
func agent(t *testing.T, node *Node) (*Engine, string, string) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc(Route, node.Info)
	mux.HandleFunc(Route+"/ping", node.Ping)
	mux.HandleFunc(Route+"/probe", node.Probe)
	mux.HandleFunc(Route+"/export", node.Export)
	mux.HandleFunc(Route+"/tickets/", node.Tickets)
	mux.HandleFunc(Route+"/receive/", node.Receive)
	mux.HandleFunc(Route+"/sends/", node.Sends)
	server := httptest.NewTLSServer(mux)
	t.Cleanup(server.Close)
	return &Engine{Client: server.Client(), Base: server.URL}, server.URL, fingerprint(server.Certificate())
}

const id = "0123456789abcdef0123456789abcdef"

func init() {
	fips.InitFIPS(false)
}

func wait(t *testing.T, e *Engine, transfer string) Status {
	t.Helper()
	var status Status
	require.Eventually(t, func() bool {
		var err error
		status, err = e.SendStatus(context.Background(), transfer)
		require.NoError(t, err)
		return status.State != StateRunning
	}, 10*time.Second, 10*time.Millisecond)
	return status
}

func TestTransferBetweenAgents(t *testing.T) {
	for _, test := range []struct {
		name, driver string
		shared       int
		want         []string
	}{
		{"everything, containerd source", "io.containerd.snapshotter.v1", 0, []string{baseLayer, appLayer, "index.json", "manifest.json"}},
		{"without the shared base, classic source", "overlay2", 1, []string{appLayer, "index.json", "manifest.json"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			from := newDaemon(t, test.driver)
			to := newDaemon(t, "overlay2")
			source, _, _ := agent(t, NewNode(engine(t, from)))
			target, address, cert := agent(t, NewNode(engine(t, to)))
			image := testImage()

			require.NoError(t, source.CheckAgent(ctx))
			require.NoError(t, source.ProbeFrom(ctx, address, cert))
			require.NoError(t, target.PutTicket(ctx, id, Ticket{TokenSHA256: TokenDigest("secret"), Tags: []string{tag}, Identity: image.Identity()}))
			send := Send{
				Spec: Spec{References: []string{tag}, Layers: image.RootFS.Layers, Shared: test.shared},
				URL:  address + Route + "/receive/" + id, Token: "secret", CertSHA256: cert,
			}
			require.NoError(t, source.StartSend(ctx, id, send))

			status := wait(t, source, id)
			require.Equal(t, StateDone, status.State, status.Error)
			require.Positive(t, status.Total)
			require.Positive(t, status.Wire)
			got := entries(t, to.loaded)
			names := []string{}
			for name := range got {
				names = append(names, name)
			}
			slices.Sort(names)
			require.Equal(t, test.want, names)
			// The destination sets only the tags it was told to expect.
			require.NotContains(t, got["manifest.json"], "nginx")
			require.NotContains(t, got["index.json"], "nginx")
			require.Contains(t, got["index.json"], "docker.io/library/app:1")

			received, err := target.TicketStatus(ctx, id)
			require.NoError(t, err)
			require.Equal(t, StateDone, received.State)

			// A token works once.
			err = Push(ctx, send.URL, "secret", cert, strings.NewReader("again"))
			require.ErrorContains(t, err, "401")
		})
	}
}

func TestReceiveNeedsTicketTokenAndPinnedCertificate(t *testing.T) {
	ctx := context.Background()
	to := newDaemon(t, "overlay2")
	target, address, cert := agent(t, NewNode(engine(t, to)))
	url := address + Route + "/receive/" + id
	image := testImage()
	require.NoError(t, target.PutTicket(ctx, id, Ticket{TokenSHA256: TokenDigest("secret"), Tags: []string{tag}, Identity: image.Identity()}))

	require.ErrorContains(t, Push(ctx, url, "wrong", cert, strings.NewReader("x")), "401")
	require.ErrorContains(t, Push(ctx, url, "secret", strings.Repeat("0", 64), strings.NewReader("x")), "another certificate")
	require.ErrorContains(t, Probe(ctx, address, strings.Repeat("0", 64)), "another certificate")
	require.Nil(t, to.loaded)

	// The right token still works, and another image under the tag is reported.
	to.image.Created = "another time"
	require.ErrorContains(t, Push(ctx, url, "secret", cert, bytes.NewReader(archive(t))), "not the image that was sent")
}

func TestPullForTheServerHost(t *testing.T) {
	ctx := context.Background()
	from := newDaemon(t, "overlay2")
	to := newDaemon(t, "overlay2")
	source, _, _ := agent(t, NewNode(engine(t, from)))
	image := testImage()

	body, total, err := source.Pull(ctx, Spec{References: []string{tag}, Layers: image.RootFS.Layers, Shared: 1})
	require.NoError(t, err)
	defer logs.CloseAndLogErr(body)
	progress := &Progress{}
	require.NoError(t, Receive(ctx, engine(t, to), body, []string{tag}, image.Identity(), progress))
	require.NotContains(t, entries(t, to.loaded), baseLayer)
	require.Contains(t, entries(t, to.loaded), appLayer)
	require.Positive(t, total)
	require.Positive(t, progress.Wire.Load())
	require.InDelta(t, total, progress.Sent.Load(), 4096)
}

func TestAnAgentKeepsAcceptingTransfers(t *testing.T) {
	ctx := context.Background()
	source, _, _ := agent(t, NewNode(engine(t, newDaemon(t, "overlay2"))))
	node := NewNode(engine(t, newDaemon(t, "overlay2")))
	target, address, cert := agent(t, node)
	image := testImage()
	// More than an Agent remembers, some of them never sent.
	for i := range 2*maxEntries + 10 {
		transfer := fmt.Sprintf("%032x", i+1)
		ticket := Ticket{TokenSHA256: TokenDigest("secret"), Tags: []string{tag}, Identity: image.Identity()}
		require.NoError(t, target.PutTicket(ctx, transfer, ticket), i)
		if i%2 == 0 {
			continue
		}
		require.NoError(t, source.StartSend(ctx, transfer, Send{
			Spec: Spec{References: []string{tag}}, URL: address + Route + "/receive/" + transfer, Token: "secret", CertSHA256: cert,
		}), i)
		status := wait(t, source, transfer)
		require.Equal(t, StateDone, status.State, status.Error)
	}
}

func TestAnUnfollowedSendIsStopped(t *testing.T) {
	ctx := context.Background()
	to := newDaemon(t, "overlay2")
	to.hold = make(chan struct{})
	node := NewNode(engine(t, newDaemon(t, "overlay2")))
	node.unpolled = 200 * time.Millisecond
	source, _, _ := agent(t, node)
	target, address, cert := agent(t, NewNode(engine(t, to)))
	// Release the held load before the servers wait for their requests.
	t.Cleanup(func() { close(to.hold) })
	image := testImage()
	require.NoError(t, target.PutTicket(ctx, id, Ticket{TokenSHA256: TokenDigest("secret"), Tags: []string{tag}, Identity: image.Identity()}))
	require.NoError(t, source.StartSend(ctx, id, Send{
		Spec: Spec{References: []string{tag}}, URL: address + Route + "/receive/" + id, Token: "secret", CertSHA256: cert,
	}))

	time.Sleep(time.Second)
	status := wait(t, source, id)
	require.Equal(t, StateFailed, status.State)
	require.Contains(t, status.Error, "no longer asked")
}

func TestSharedLayersFollowsTheChain(t *testing.T) {
	image := testImage()
	other := testImage()
	require.Equal(t, 2, SharedLayers(&image, []Image{other}))
	other.RootFS.Layers = []string{"sha256:aaa", "sha256:zzz"}
	require.Equal(t, 1, SharedLayers(&image, []Image{other}))
	// The same layer on top of another one cannot be reused.
	other.RootFS.Layers = []string{"sha256:zzz", "sha256:bbb"}
	require.Equal(t, 0, SharedLayers(&image, []Image{other}))
	// A file a later layer needs again is not left out.
	require.Empty(t, dropped([]string{"a", "b", "a"}, 1))
}

func TestIdentityIgnoresIDAndOrder(t *testing.T) {
	a, b := testImage(), testImage()
	b.ID, b.Config = "sha256:2", json.RawMessage(`{"Env":null,"Cmd":["x"]}`)
	require.Equal(t, a.Identity(), b.Identity())
	b.Config = json.RawMessage(`{"Env":null,"Cmd":["y"]}`)
	require.NotEqual(t, a.Identity(), b.Identity())
}

// Inspections of one image, as API 1.47 and 1.52 answer them.
func TestIdentityIsTheSameAcrossAPIVersions(t *testing.T) {
	older, newer := testImage(), testImage()
	older.Config = json.RawMessage(`{"Hostname":"","Domainname":"","User":"","AttachStdin":false,"AttachStdout":false,"Tty":false,
		"OpenStdin":false,"StdinOnce":false,"Env":["A=1"],"Cmd":["x"],"Image":"","Volumes":null,"WorkingDir":"/","Entrypoint":null,
		"OnBuild":null,"Labels":null,"ArgsEscaped":true,"Healthcheck":{"Test":["CMD","true"],"Interval":5}}`)
	newer.Config = json.RawMessage(`{"Env":["A=1"],"Cmd":["x"],"WorkingDir":"/","Healthcheck":{"Interval":5,"Test":["CMD","true"]}}`)
	require.Equal(t, older.Identity(), newer.Identity())

	older.Created, newer.Created = "0001-01-01T00:00:00Z", ""
	require.Equal(t, older.Identity(), newer.Identity())

	newer.Config = json.RawMessage(`{"Env":["A=2"],"Cmd":["x"],"WorkingDir":"/","Healthcheck":{"Interval":5,"Test":["CMD","true"]}}`)
	require.NotEqual(t, older.Identity(), newer.Identity())
}

func TestRunsOn(t *testing.T) {
	image := Image{Os: "linux", Architecture: "arm", Variant: "v7"}
	require.True(t, image.RunsOn(Info{OSType: "linux", Architecture: "armv7l"}))
	require.False(t, image.RunsOn(Info{OSType: "linux", Architecture: "armv6l"}))
	require.False(t, image.RunsOn(Info{OSType: "linux", Architecture: "x86_64"}))
	require.False(t, image.RunsOn(Info{OSType: "windows", Architecture: "armv7l"}))
	image.Variant = "v6"
	require.True(t, image.RunsOn(Info{OSType: "linux", Architecture: "armv7l"}))
}

func TestLimit(t *testing.T) {
	data := bytes.Repeat([]byte("x"), 600_000)
	started := time.Now()
	n, err := io.Copy(io.Discard, Limit(context.Background(), bytes.NewReader(data), 1_000_000))
	require.NoError(t, err)
	require.EqualValues(t, len(data), n)
	require.InDelta(t, 600*time.Millisecond, time.Since(started), float64(250*time.Millisecond))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = io.Copy(io.Discard, Limit(ctx, bytes.NewReader(data), 1000))
	require.ErrorIs(t, err, context.Canceled)
}
