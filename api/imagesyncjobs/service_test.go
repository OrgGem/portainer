package imagesyncjobs_test

import (
	"archive/tar"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/datastore"
	"github.com/portainer/portainer/api/imagesyncjobs"
	"github.com/portainer/portainer/pkg/fips"
	"github.com/portainer/portainer/pkg/imagesync"

	"github.com/segmentio/encoding/json"
	"github.com/stretchr/testify/require"
)

func init() {
	fips.InitFIPS(false)
}

// daemon holds images by ID. Its export carries a manifest and, as the image's
// configuration, the whole image, so that a load can rebuild it.
type daemon struct {
	mu     sync.Mutex
	images map[string]imagesync.Image
	loads  int
	// hold delays a load until it is closed.
	hold chan struct{}
}

type manifest struct {
	Config   string
	RepoTags []string
	Layers   []string
}

const configFile = "blobs/sha256/c0ff"

func (d *daemon) find(reference string) (string, bool) {
	for id, image := range d.images {
		if id == reference || slices.Contains(image.RepoTags, reference) {
			return id, true
		}
	}
	return "", false
}

// assign moves a tag to an image.
func (d *daemon) assign(id, tag string) {
	for other, image := range d.images {
		image.RepoTags = slices.DeleteFunc(slices.Clone(image.RepoTags), func(t string) bool { return t == tag })
		d.images[other] = image
	}
	image := d.images[id]
	image.RepoTags = append(image.RepoTags, tag)
	d.images[id] = image
}

func (d *daemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/images/load" {
		if d.hold != nil {
			select {
			case <-d.hold:
			case <-r.Context().Done():
				return
			}
		}
		reader := tar.NewReader(r.Body)
		var image imagesync.Image
		var entries []manifest
		for {
			header, err := reader.Next()
			if err != nil {
				break
			}
			switch header.Name {
			case configFile:
				_ = json.NewDecoder(reader).Decode(&image)
			case "manifest.json":
				_ = json.NewDecoder(reader).Decode(&entries)
			}
		}
		if len(entries) == 1 && image.Created != "" {
			d.mu.Lock()
			defer d.mu.Unlock()
			d.loads++
			image.ID, image.RepoTags = "sha256:loaded", nil
			d.images[image.ID] = image
			for _, tag := range entries[0].RepoTags {
				d.assign(image.ID, tag)
			}
			return
		}
		_, _ = w.Write([]byte(`{"error":"invalid archive"}`))
		return
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/images/")
	switch {
	case r.URL.Path == "/info":
		_ = json.NewEncoder(w).Encode(map[string]any{"Architecture": "x86_64", "OSType": "linux"})
	case r.URL.Path == "/images/json":
		list := []map[string]string{}
		for id := range d.images {
			list = append(list, map[string]string{"Id": id})
		}
		_ = json.NewEncoder(w).Encode(list)
	case path == "get":
		tags := r.URL.Query()["names"]
		id, found := d.find(tags[0])
		if !found {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		config, _ := json.Marshal(d.images[id])
		data, _ := json.Marshal([]manifest{{Config: configFile, RepoTags: tags, Layers: []string{}}})
		writer := tar.NewWriter(w)
		for name, content := range map[string][]byte{configFile: config, "manifest.json": data} {
			_ = writer.WriteHeader(&tar.Header{Name: name, Size: int64(len(content)), Typeflag: tar.TypeReg})
			_, _ = writer.Write(content)
		}
		_ = writer.Close()
	case strings.HasSuffix(path, "/json"):
		id, found := d.find(strings.TrimSuffix(path, "/json"))
		if !found {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(d.images[id])
	case strings.HasSuffix(path, "/tag"):
		id, found := d.find(strings.TrimSuffix(path, "/tag"))
		if !found {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		d.assign(id, r.URL.Query().Get("repo")+":"+r.URL.Query().Get("tag"))
		w.WriteHeader(http.StatusCreated)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (d *daemon) named(tag string) (imagesync.Image, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	id, found := d.find(tag)
	return d.images[id], found
}

func image(id, created string, tags ...string) imagesync.Image {
	i := imagesync.Image{ID: id, Created: created, Os: "linux", Architecture: "amd64", RepoTags: tags, Size: 100, Config: json.RawMessage(`{}`)}
	i.RootFS.Layers = []string{"sha256:" + created}
	return i
}

// The environments of a test: the Server's own host, two Agents and a
// third Agent without image sync.
const (
	localID portainer.EndpointID = iota + 1
	agentA
	agentB
	oldAgent
)

type fixture struct {
	// mute makes the source Agent stop answering questions about its send.
	mute    atomic.Bool
	stopped atomic.Int32
	store   *datastore.Store
	service *imagesyncjobs.Service
	daemons map[portainer.EndpointID]*daemon
	hosts   map[portainer.EndpointID]*imagesyncjobs.Host
}

func (f *fixture) connect(ep *portainer.Endpoint) (*imagesyncjobs.Host, error) {
	if host, found := f.hosts[ep.ID]; found {
		return host, nil
	}
	return nil, errors.New("unknown")
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	_, store := datastore.MustNewTestStore(t, true, false)
	f := &fixture{store: store, daemons: map[portainer.EndpointID]*daemon{}, hosts: map[portainer.EndpointID]*imagesyncjobs.Host{}}
	names := map[portainer.EndpointID]string{localID: "local", agentA: "a", agentB: "b", oldAgent: "old"}
	for id, name := range names {
		require.NoError(t, store.Endpoint().Create(&portainer.Endpoint{ID: id, Name: name}))
		d := &daemon{images: map[string]imagesync.Image{}}
		f.daemons[id] = d
		plain := httptest.NewServer(d)
		t.Cleanup(plain.Close)
		host := &imagesyncjobs.Host{Name: name, Engine: &imagesync.Engine{Client: plain.Client(), Base: plain.URL, Local: true}}
		if id != localID {
			// An Agent serves the Docker API and the image sync endpoints.
			node := imagesync.NewNode(host.Engine)
			mux := http.NewServeMux()
			mux.Handle("/", d)
			if id != oldAgent {
				mux.HandleFunc(imagesync.Route, node.Info)
				mux.HandleFunc(imagesync.Route+"/ping", node.Ping)
				mux.HandleFunc(imagesync.Route+"/probe", node.Probe)
				mux.HandleFunc(imagesync.Route+"/export", node.Export)
				mux.HandleFunc(imagesync.Route+"/tickets/", node.Tickets)
				mux.HandleFunc(imagesync.Route+"/receive/", node.Receive)
				mux.HandleFunc(imagesync.Route+"/sends/", node.Sends)
			}
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasPrefix(r.URL.Path, imagesync.Route+"/sends/") {
					if r.Method == http.MethodGet && f.mute.Load() {
						w.WriteHeader(http.StatusBadGateway)
						return
					}
					if r.Method == http.MethodDelete {
						f.stopped.Add(1)
					}
				}
				mux.ServeHTTP(w, r)
			}))
			t.Cleanup(server.Close)
			host = &imagesyncjobs.Host{Name: name, Engine: &imagesync.Engine{Client: server.Client(), Base: server.URL}, Agent: server.URL}
		}
		f.hosts[id] = host
	}
	f.start(t)
	return f
}

func (f *fixture) start(t *testing.T) {
	t.Helper()
	service, err := imagesyncjobs.NewService(f.store, f.connect)
	require.NoError(t, err)
	service.SetPoll(5 * time.Millisecond)
	f.service = service
}

func (f *fixture) run(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.service.Run(ctx)
	}()
	t.Cleanup(func() { cancel(); <-done })
}

func (f *fixture) finished(t *testing.T, id string) imagesyncjobs.Job {
	t.Helper()
	var job imagesyncjobs.Job
	require.Eventually(t, func() bool {
		for _, j := range f.service.List() {
			if j.ID == id {
				job = j
				return j.Finished > 0
			}
		}
		return false
	}, 10*time.Second, 5*time.Millisecond)
	return job
}

func request(source portainer.EndpointID, targets ...portainer.EndpointID) imagesyncjobs.Request {
	return imagesyncjobs.Request{SourceEndpointID: source, TargetEndpointIDs: targets,
		Images: []imagesyncjobs.ImageSelection{{ID: "sha256:app", Tags: []string{"app:1"}}}}
}

func TestCopiesBetweenEveryKindOfHost(t *testing.T) {
	for _, test := range []struct {
		name    string
		source  portainer.EndpointID
		targets []portainer.EndpointID
	}{
		{"agent to agent", agentA, []portainer.EndpointID{agentB}},
		{"server host to agents", localID, []portainer.EndpointID{agentA, agentB}},
		{"agent to server host", agentA, []portainer.EndpointID{localID}},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture(t)
			app := image("sha256:app", "one", "app:1")
			f.daemons[test.source].images[app.ID] = app
			f.run(t)

			submitted, err := f.service.Submit(context.Background(), request(test.source, test.targets...), "admin")
			require.NoError(t, err)
			require.Equal(t, portainer.DefaultImageSyncBandwidthMBps, submitted.BandwidthMBps)
			job := f.finished(t, submitted.ID)

			require.Equal(t, imagesyncjobs.StatusDone, job.Status, job.Items)
			require.Len(t, job.Items, len(test.targets))
			for _, item := range job.Items {
				require.Equal(t, imagesyncjobs.StatusDone, item.Status, item.Detail)
				require.Equal(t, imagesyncjobs.ActionCopy, item.Action)
				require.Positive(t, item.Wire)
				got, found := f.daemons[item.TargetID].named("app:1")
				require.True(t, found)
				require.Equal(t, app.Identity(), got.Identity())
			}
		})
	}
}

func TestPlanAndSkips(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.daemons[agentA].images["sha256:app"] = image("sha256:app", "one", "app:1")
	// The server host has it under another ID and name, b has another image
	// under the tag.
	f.daemons[localID].images["sha256:same"] = image("sha256:same", "one", "other:1")
	f.daemons[agentB].images["sha256:else"] = image("sha256:else", "two", "app:1")

	items, err := f.service.Plan(ctx, request(agentA, localID, agentB, oldAgent))
	require.NoError(t, err)
	require.Equal(t, imagesyncjobs.ActionTag, items[0].Action)
	require.Equal(t, imagesyncjobs.ActionBlocked, items[1].Action)
	require.Contains(t, items[1].Detail, "another image")
	require.Equal(t, imagesyncjobs.ActionBlocked, items[2].Action)
	require.Contains(t, items[2].Detail, "update the Companion Agent")

	f.run(t)
	submitted, err := f.service.Submit(ctx, request(agentA, localID, agentB), "admin")
	require.NoError(t, err)
	job := f.finished(t, submitted.ID)
	require.Equal(t, imagesyncjobs.StatusDone, job.Status)
	require.Equal(t, imagesyncjobs.StatusDone, job.Items[0].Status)
	require.Equal(t, imagesyncjobs.StatusSkipped, job.Items[1].Status)
	require.Zero(t, f.daemons[localID].loads, "tagging sends nothing")
	_, found := f.daemons[localID].named("app:1")
	require.True(t, found)
	kept, _ := f.daemons[agentB].named("app:1")
	require.Equal(t, "two", kept.Created)

	// Overwriting is a choice, and an image already there is left alone.
	overwrite := request(agentA, localID, agentB)
	overwrite.OverwriteTags = true
	submitted, err = f.service.Submit(ctx, overwrite, "admin")
	require.NoError(t, err)
	job = f.finished(t, submitted.ID)
	require.Equal(t, imagesyncjobs.StatusSkipped, job.Items[0].Status)
	require.Equal(t, imagesyncjobs.StatusDone, job.Items[1].Status, job.Items[1].Detail)
	moved, _ := f.daemons[agentB].named("app:1")
	require.Equal(t, "one", moved.Created)
}

func TestRejectsBadRequests(t *testing.T) {
	f := newFixture(t)
	f.daemons[agentA].images["sha256:app"] = image("sha256:app", "one", "app:1")
	for name, change := range map[string]func(*imagesyncjobs.Request){
		"no destination":        func(r *imagesyncjobs.Request) { r.TargetEndpointIDs = nil },
		"source as destination": func(r *imagesyncjobs.Request) { r.TargetEndpointIDs = []portainer.EndpointID{agentA} },
		"destination twice":     func(r *imagesyncjobs.Request) { r.TargetEndpointIDs = []portainer.EndpointID{agentB, agentB} },
		"no image":              func(r *imagesyncjobs.Request) { r.Images = nil },
		"tag of another image":  func(r *imagesyncjobs.Request) { r.Images[0].Tags = []string{"nginx:latest"} },
		"unknown image":         func(r *imagesyncjobs.Request) { r.Images[0].ID = "sha256:gone" },
		"image by name":         func(r *imagesyncjobs.Request) { r.Images[0].ID = "app:1" },
		"path in the image id":  func(r *imagesyncjobs.Request) { r.Images[0].ID = "sha256:a/../../containers" },
	} {
		r := request(agentA, agentB)
		change(&r)
		_, err := f.service.Submit(context.Background(), r, "admin")
		require.Error(t, err, name)
	}
	require.Empty(t, f.service.List())
}

func TestCancelAndRestart(t *testing.T) {
	f := newFixture(t)
	f.daemons[agentA].images["sha256:app"] = image("sha256:app", "one", "app:1")
	hold := make(chan struct{})
	t.Cleanup(func() { close(hold) })
	f.daemons[agentB].hold = hold

	running, err := f.service.Submit(context.Background(), request(agentA, agentB), "admin")
	require.NoError(t, err)
	queued, err := f.service.Submit(context.Background(), request(agentA, agentB), "admin")
	require.NoError(t, err)
	require.NoError(t, f.service.Cancel(queued.ID))

	// A restart reports what had not finished, and keeps the history.
	f.start(t)
	jobs := f.service.List()
	require.Len(t, jobs, 2)
	statuses := map[string]string{jobs[0].ID: jobs[0].Status, jobs[1].ID: jobs[1].Status}
	require.Equal(t, imagesyncjobs.StatusFailed, statuses[running.ID])
	require.Equal(t, imagesyncjobs.StatusCancelled, statuses[queued.ID])

	f.run(t)
	next, err := f.service.Submit(context.Background(), request(agentA, agentB), "admin")
	require.NoError(t, err)
	require.Eventually(t, func() bool { return f.service.List()[0].Items[0].Status == imagesyncjobs.StatusRunning }, 5*time.Second, 5*time.Millisecond)
	require.NoError(t, f.service.Cancel(next.ID))
	job := f.finished(t, next.ID)
	require.Equal(t, imagesyncjobs.StatusCancelled, job.Status)
	require.Equal(t, imagesyncjobs.StatusCancelled, job.Items[0].Status)
	require.ErrorIs(t, f.service.Cancel(next.ID), imagesyncjobs.ErrNotActive)
}

func TestShutdownLeavesTheJobForTheNextStartToReport(t *testing.T) {
	f := newFixture(t)
	f.daemons[agentA].images["sha256:app"] = image("sha256:app", "one", "app:1")
	hold := make(chan struct{})
	t.Cleanup(func() { close(hold) })
	f.daemons[agentB].hold = hold

	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.service.Run(ctx)
	}()
	_, err := f.service.Submit(context.Background(), request(agentA, agentB), "admin")
	require.NoError(t, err)
	require.Eventually(t, func() bool { return f.service.List()[0].Items[0].Status == imagesyncjobs.StatusRunning }, 5*time.Second, 5*time.Millisecond)
	stop()
	<-done

	f.start(t)
	job := f.service.List()[0]
	require.Equal(t, imagesyncjobs.StatusFailed, job.Status)
	require.Contains(t, job.Items[0].Detail, "restart")
}

func TestGivingUpStopsTheSend(t *testing.T) {
	for name, test := range map[string]struct {
		mute         bool
		source       portainer.EndpointID
		lost, stall  time.Duration
		detail       string
		stopsTheSend bool
	}{
		"silent source Agent":     {true, agentA, 100 * time.Millisecond, time.Minute, "lost contact", true},
		"transfer standing still": {false, agentA, time.Minute, 200 * time.Millisecond, "no progress", true},
		"from the Server host":    {false, localID, time.Minute, 200 * time.Millisecond, "no progress", false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.service.SetLimits(test.lost, test.stall)
			app := image("sha256:app", "one", "app:1")
			f.daemons[test.source].images[app.ID] = app
			hold := make(chan struct{})
			t.Cleanup(func() { close(hold) })
			f.daemons[agentB].hold = hold
			f.mute.Store(test.mute)
			f.run(t)

			submitted, err := f.service.Submit(context.Background(), request(test.source, agentB), "admin")
			require.NoError(t, err)
			job := f.finished(t, submitted.ID)
			require.Equal(t, imagesyncjobs.StatusFailed, job.Status)
			require.Contains(t, job.Items[0].Detail, test.detail)
			if test.stopsTheSend {
				require.Positive(t, f.stopped.Load())
			}
		})
	}
}
