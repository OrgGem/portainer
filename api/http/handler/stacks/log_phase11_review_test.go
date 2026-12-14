package stacks

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	portainer "github.com/portainer/portainer/api"
	dc "github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/api/stacks/logexport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReviewHandoffReaderReadiness(t *testing.T) {
	binary := os.Getenv("TEST_VECTOR_BINARY")
	if binary == "" {
		t.Skip("requires TEST_VECTOR_BINARY")
	}
	h, db, _, ep := managedFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	source := strings.Repeat("a", 64)
	address := filepath.Join(t.TempDir(), "docker.sock")
	ep.URL = "unix://" + address
	require.NoError(t, db.Endpoint().UpdateEndpoint(ep.ID, ep))
	h.DockerClientFactory = dc.NewClientFactory(nil, nil)
	u := &portainer.User{Username: "review", Role: portainer.AdministratorRole}
	require.NoError(t, db.User().Create(u))
	rule := logexport.Rule{ID: "6ba7b810-9dad-41d1-80b4-00c04fd430c8", SourceID: "container/" + source, EnabledBy: u.ID, EnabledAt: time.Now().Add(-time.Hour).UnixNano(), Version: 1, Definition: logexport.Definition{DestinationID: "12345678-1234-4321-8432-000000000000", Path: "logs", Stream: "both", Parser: "text"}}
	c := logexport.Config{Version: 1, Rules: []logexport.Rule{rule}, Destinations: []logexport.Destination{{ID: rule.Definition.DestinationID, Name: "test", Kind: "Host"}}}
	require.NoError(t, db.Connection().UpdateObject(logexport.Bucket, []byte("1"), &c))
	l, err := net.Listen("unix", address)
	require.NoError(t, err)
	observed := make(chan string, 2)
	release := make(chan struct{})
	s := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		w.Header().Set("API-Version", "1.47")
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(path, "/_ping"):
			fmt.Fprint(w, "OK")
		case strings.HasSuffix(path, "/containers/json"):
			fmt.Fprintf(w, "[{\"Id\":%q,\"Names\":[\"/review\"],\"State\":\"running\"}]", source)
		case strings.HasSuffix(path, source+"/json"):
			fmt.Fprintf(w, "{\"Id\":%q,\"Config\":{\"Image\":\"alpine\"},\"HostConfig\":{\"LogConfig\":{\"Type\":\"json-file\"}}}", source)
		case strings.HasSuffix(path, source+"/logs"):
			observed <- r.URL.Query().Get("since")
			select {
			case <-release:
			case <-ctx.Done():
			}
			w.WriteHeader(500)
			fmt.Fprint(w, "{\"message\":\"simulated transient error\"}")
		default:
			http.Error(w, "not found", 404)
		}
	})}
	go s.Serve(l)
	defer s.Close()
	root := t.TempDir()
	require.NoError(t, os.Chmod(root, 0700))
	host, err := logexport.OpenHost(ctx, root, binary)
	require.NoError(t, err)
	require.NoError(t, host.Start())
	rt := &logRuntime{ctx: ctx, host: host, status: map[string]runtimeStatus{}, resumeAfter: time.Unix(1800000003, 0)}
	h.exports = rt
	boundary := time.Unix(1800000000, 0)
	h.reconcileFeeds(rt, boundary, rt.resumeAfter)
	readSince := func() string {
		select {
		case t0 := <-observed:
			return t0
		case <-time.After(4 * time.Second):
			t.Fatal("no Docker read")
			return ""
		}
	}
	first := readSince()
	ready := rt.hasReaders(1)
	close(release)
	require.Len(t, rt.active, 1)
	// A pending request is no longer counted as a reader. Wait specifically
	// for the failed request to exit before triggering the retry.
	for _, feed := range rt.active {
		select {
		case <-feed.done:
		case <-time.After(2 * time.Second):
			t.Fatal("reader did not exit")
		}
	}
	h.reconcileFeeds(rt, rt.resumeAfter, time.Time{})
	retry := readSince()
	t.Logf("readiness while Docker request blocked=%v, since=%s, retry=%s", ready, first, retry)
	cancel()
	require.Eventually(t, func() bool { return rt.workers.Load() == 0 }, 2*time.Second, 10*time.Millisecond)
	assert.False(t, ready, "reported active before opening stream")
	require.Equal(t, first, retry)
}

func TestReviewDowngradedHelpers(t *testing.T) {
	for _, mode := range []string{"read", "delivery", "trim"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			address := filepath.Join(t.TempDir(), "docker.sock")
			l, err := net.Listen("unix", address)
			require.NoError(t, err)
			image := make(chan string, 1)
			s := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("API-Version", "1.47")
				w.Header().Set("Content-Type", "application/json")
				if strings.HasSuffix(r.URL.Path, "/_ping") {
					fmt.Fprint(w, "OK")
					return
				}
				if strings.HasSuffix(r.URL.Path, "/containers/create") {
					var conf struct{ Image string }
					if json.NewDecoder(r.Body).Decode(&conf) == nil {
						image <- conf.Image
					}
				}
				w.WriteHeader(404)
				fmt.Fprint(w, "{\"message\":\"image missing in fake daemon\"}")
			})}
			go s.Serve(l)
			defer s.Close()
			ep := &portainer.Endpoint{ID: 1, Type: portainer.DockerEnvironment, URL: "unix://" + address}
			d, err := dc.NewClientFactory(nil, nil).CreateClient(ep, "", nil)
			require.NoError(t, err)
			defer d.Close()
			reg := collectorRegistration{ContainerID: "demo", Volume: "demo-volume", InstalledImage: previousImage}
			target := &dockerApply{d: d, reg: reg, ep: ep.ID}
			switch mode {
			case "read":
				_, _ = target.read(ctx, logexport.AckFile)
			case "trim":
				target.reader.trim = true
				_ = target.stage(ctx, nil, nil)
			case "delivery":
				_, _ = probeLoopback(ctx, d, reg, true, nil)
			}
			select {
			case got := <-image:
				t.Logf("%s on %s requested image %s", mode, imageVersion(reg.InstalledImage), imageVersion(got))
				require.Equal(t, reg.InstalledImage, got)
			case <-time.After(2 * time.Second):
				t.Fatal("expected a container create request")
			}
		})
	}
}
