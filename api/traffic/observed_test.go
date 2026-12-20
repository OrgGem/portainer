package traffic

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/docker/docker/client"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/datastore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func observationState(now int64) State {
	r := exampleRoute()
	r.AccessLog = true
	return State{
		HostID: "private-host", Status: "Synced", Generation: 9,
		Pair:    Pair{Token: "private-token", Proxy: strings.Repeat("a", 64), ProxyID: "private-image"},
		Applied: Revision{Number: 7, Marker: "private-marker", Created: now - 100, Routes: []Route{r}},
		Audit: []AuditEvent{
			{Action: "draft", Revision: 7, At: now - 5},
			{Action: "confirm", Operation: "private-marker", Revision: 7, Result: "Synced", At: now - 90},
		},
	}
}

func TestReadObservedDoesNotOpenDockerWithoutVerifiedConfiguration(t *testing.T) {
	_, ds := datastore.MustNewTestStore(t, true, false)
	db := ds.Connection()
	for _, tc := range []struct {
		name   string
		edit   func(*State)
		status string
	}{
		{"absent", func(s *State) { s.Pair.Token = "" }, "not_installed"},
		{"empty", func(s *State) { s.Applied.Routes = nil }, "disabled"},
		{"logging off", func(s *State) { s.Applied.Routes[0].AccessLog = false }, "disabled"},
		{"disabled route", func(s *State) { s.Applied.Routes[0].Disabled = true }, "disabled"},
		{"pending", func(s *State) { s.Pending = &Revision{Number: 8} }, "not_synced"},
		{"replacing", func(s *State) { s.Retiring = &Pair{} }, "not_synced"},
		{"drift", func(s *State) { s.Status = "Drift detected" }, "not_synced"},
		{"mutable name", func(s *State) { s.Pair.Proxy = "private-alias" }, "not_synced"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := observationState(time.Now().Unix())
			tc.edit(&state)
			require.NoError(t, db.UpdateObject(portainer.TrafficBucket, portainer.TrafficKey(3), &state))
			got := ReadObserved(t.Context(), db, 3, 60, func() (*client.Client, error) {
				t.Fatal("must not connect to Docker")
				return nil, nil
			})
			require.Equal(t, tc.status, got.Status)
			require.NotNil(t, got.Routes)
			raw, err := json.Marshal(got)
			require.NoError(t, err)
			require.NotContains(t, string(raw), "private")
			current, err := load(db, 3)
			require.NoError(t, err)
			require.Equal(t, state, current)
		})
	}
}

func TestReadObservedReadOnlyWindowAndIdentity(t *testing.T) {
	_, ds := datastore.MustNewTestStore(t, true, false)
	db := ds.Connection()
	for _, tc := range []struct {
		name     string
		status   string
		readLogs bool
	}{
		{"complete", "ok", true},
		{"restarted", "ok", true},
		{"partial", "partial", true},
		{"short window", "ok", true},
		{"wrong owner", "not_synced", false},
		{"different host", "not_synced", false},
		{"wrong image", "not_synced", false},
		{"wrong container", "not_synced", false},
		{"stopped", "not_synced", false},
		{"no confirmation", "not_synced", false},
		{"expired confirmation", "not_synced", false},
		{"concurrent deployment", "not_synced", true},
		{"unreadable driver", "unavailable", true},
		{"broken stream", "unavailable", true},
		{"canceled", "unavailable", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now().Unix()
			state := observationState(now)
			window := 300
			if tc.name == "no confirmation" {
				state.Audit = nil
			}
			if tc.name == "expired confirmation" {
				state.Audit[1].Operation = "stale"
			}
			if tc.name == "short window" {
				window = 60
			}
			require.NoError(t, db.UpdateObject(portainer.TrafficBucket, portainer.TrafficKey(3), &state))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var logs atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodGet, r.Method)
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/v1.45/info":
					id := state.HostID
					if tc.name == "different host" {
						id = "other-host"
					}
					fmt.Fprintf(w, `{"ID":%q,"OSType":"linux","Swarm":{"LocalNodeState":"inactive"}}`, id)
				case "/v1.45/containers/" + state.Pair.Proxy + "/json":
					id, token, image := state.Pair.Proxy, state.Pair.Token, state.Pair.ProxyID
					started := now - 300
					switch tc.name {
					case "wrong owner":
						token = "wrong-owner"
					case "wrong image":
						image = "wrong-image"
					case "wrong container":
						id = strings.Repeat("b", 64)
					case "restarted":
						started = now - 30
					}
					fmt.Fprintf(w, `{"Id":%q,"Image":%q,"Config":{"Labels":{%q:%q}},"State":{"Running":%t,"StartedAt":%q}}`, id, image, owner, token, tc.name != "stopped", time.Unix(started, 5000).UTC().Format(time.RFC3339Nano))
				case "/v1.45/containers/" + state.Pair.Proxy + "/logs":
					logs.Add(1)
					q := r.URL.Query()
					assert.Equal(t, "1", q.Get("stdout"))
					assert.Equal(t, "1", q.Get("timestamps"))
					assert.Equal(t, "5001", q.Get("tail"))
					assert.Empty(t, q.Get("stderr"))
					assert.Empty(t, q.Get("follow"))
					until, err := strconv.ParseInt(q.Get("until"), 10, 64)
					assert.NoError(t, err)
					since := max(until-int64(window), now-89)
					if tc.name == "restarted" {
						since = now - 29
					}
					assert.Equal(t, strconv.FormatInt(since, 10), q.Get("since"))
					switch tc.name {
					case "unreadable driver":
						http.Error(w, "private-docker-error", http.StatusInternalServerError)
						return
					case "broken stream":
						_, _ = w.Write([]byte("invalid"))
						return
					case "concurrent deployment":
						changed := state
						changed.Applied.Number++
						assert.NoError(t, db.UpdateObject(portainer.TrafficBucket, portainer.TrafficKey(3), &changed))
					case "canceled":
						cancel()
						return
					}
					line := fmt.Sprintf("%s {\"client_ip\":\"10.0.0.3\",\"method\":\"GET\",\"path\":\"/private\",\"status\":200,\"bytes\":162,\"duration_ms\":8,\"backend\":%q,\"target\":%q}\n", time.Unix(now-2, 0).UTC().Format(time.RFC3339Nano), backend(state.Applied.Routes[0]), state.Applied.Routes[0].Source)
					if tc.name == "partial" {
						line += "malformed private\n"
					}
					writeDockerStream(w, []byte(line))
				default:
					t.Errorf("unexpected Docker call %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			got := ReadObserved(ctx, db, 3, window, func() (*client.Client, error) {
				return client.NewClientWithOpts(client.WithHost(srv.URL), client.WithVersion("1.45"))
			})
			require.Equal(t, tc.status, got.Status)
			if tc.readLogs {
				require.Equal(t, int32(1), logs.Load())
			} else {
				require.Zero(t, logs.Load())
			}
			if got.Status == "ok" || got.Status == "partial" {
				require.Len(t, got.Routes, 1)
				require.Equal(t, 1, got.Routes[0].Count)
				require.Equal(t, 1, got.Routes[0].Http2xx)
				require.Equal(t, int64(162), got.Routes[0].Bytes)
				require.Equal(t, tc.name == "partial", got.Skipped == 1)
			} else {
				for _, row := range got.Routes {
					require.Zero(t, row.Count)
				}
			}
			raw, err := json.Marshal(got)
			require.NoError(t, err)
			for _, value := range []string{"private", "10.0.0.3", state.Applied.Routes[0].Source, state.Applied.Routes[0].Host} {
				require.NotContains(t, string(raw), value)
			}
		})
	}
}

func TestReadObservedConfirmedAtSurvivesAuditEvictionAndSameSecondReplace(t *testing.T) {
	_, ds := datastore.MustNewTestStore(t, true, false)
	db := ds.Connection()
	now := time.Now().Unix()

	for _, tc := range []struct {
		name      string
		editState func(*State)
		started   int64
		wantSince int64
	}{
		{
			name: "confirmedAt survives audit ring eviction",
			editState: func(s *State) {
				s.Applied.ConfirmedAt = now - 90
				s.Audit = nil
				for i := 0; i < 105; i++ {
					record(s, 1, "draft", fmt.Sprintf("op-%d", i), "Requested")
				}
			},
			started:   now - 300,
			wantSince: now - 89,
		},
		{
			name: "same-second replacement without confirm audit event",
			editState: func(s *State) {
				// Simulate replace() bumping Revision.Number + Created and booting
				// the replacement proxy container in the same second, with no
				// "confirm" audit entry recorded for the replaced revision.
				s.Applied.Number++
				s.Applied.Created = now - 50
				s.Applied.ConfirmedAt = now - 50
				s.Audit = nil
			},
			started:   now - 50,
			wantSince: now - 49,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := observationState(now)
			tc.editState(&state)
			require.NoError(t, db.UpdateObject(portainer.TrafficBucket, portainer.TrafficKey(4), &state))

			var gotSince string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/v1.45/info":
					fmt.Fprintf(w, `{"ID":%q,"OSType":"linux","Swarm":{"LocalNodeState":"inactive"}}`, state.HostID)
				case "/v1.45/containers/" + state.Pair.Proxy + "/json":
					fmt.Fprintf(w, `{"Id":%q,"Image":%q,"Config":{"Labels":{%q:%q}},"State":{"Running":true,"StartedAt":%q}}`,
						state.Pair.Proxy, state.Pair.ProxyID, owner, state.Pair.Token,
						time.Unix(tc.started, 0).UTC().Format(time.RFC3339Nano))
				case "/v1.45/containers/" + state.Pair.Proxy + "/logs":
					gotSince = r.URL.Query().Get("since")
					line := fmt.Sprintf("%s {\"client_ip\":\"10.0.0.3\",\"method\":\"GET\",\"path\":\"/ok\",\"status\":200,\"bytes\":100,\"duration_ms\":5,\"backend\":%q,\"target\":%q}\n",
						time.Unix(now-2, 0).UTC().Format(time.RFC3339Nano), backend(state.Applied.Routes[0]), state.Applied.Routes[0].Source)
					writeDockerStream(w, []byte(line))
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			got := ReadObserved(t.Context(), db, 4, 300, func() (*client.Client, error) {
				return client.NewClientWithOpts(client.WithHost(srv.URL), client.WithVersion("1.45"))
			})
			require.Equal(t, "ok", got.Status)
			require.Equal(t, strconv.FormatInt(tc.wantSince, 10), gotSince)
			require.Len(t, got.Routes, 1)
			require.Equal(t, 1, got.Routes[0].Count)
		})
	}
}
