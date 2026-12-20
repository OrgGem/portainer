package stacks

import (
	"archive/tar"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/client"
	"github.com/google/uuid"
	"github.com/portainer/portainer/api/stacks/logexport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func elasticTestDocker(t *testing.T, handler http.HandlerFunc) *client.Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	cli, err := client.NewClientWithOpts(client.WithVersion("1.45"), client.WithHost("tcp://"+server.Listener.Addr().String()), client.WithHTTPClient(server.Client()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = cli.Close() })
	return cli
}

func TestElasticKeyTransfer(t *testing.T) {
	const key = "local-test-key"
	const id = "ba919835-eb9b-47c7-aed7-ec2b50fe79da"
	reg := collectorRegistration{Volume: "managed", InstalledImage: collectorImage}
	for _, invalid := range []string{"", strings.ToUpper(id), "../managed", uuid.Nil.String(), "{" + id + "}"} {
		require.ErrorIs(t, writeElasticKey(t.Context(), nil, reg, invalid, key), logexport.ErrInvalid)
	}
	t.Run("external collector uses verified ImageID instead of mutable InstalledImage tag", func(t *testing.T) {
		var helperImage string
		cli := elasticTestDocker(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case strings.HasSuffix(r.URL.Path, "/containers/create"):
				var conf container.CreateRequest
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&conf))
				helperImage = conf.Image
				_, _ = io.WriteString(w, `{"Id":"helper"}`)
			case strings.HasSuffix(r.URL.Path, "/containers/helper/start"), r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/containers/helper"):
				w.WriteHeader(http.StatusNoContent)
			case strings.HasSuffix(r.URL.Path, "/containers/helper/wait"):
				_, _ = io.WriteString(w, `{"StatusCode":0}`)
			default:
				t.Errorf("unexpected Docker API call %s", r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		})
		extReg := collectorRegistration{
			Volume:         "external",
			InstalledImage: "mutable-tag:latest",
			External: &logexport.ExternalCollector{
				ImageID: "sha256:verified-image-digest",
				Config:  logexport.ExternalMount{Type: "volume", Source: "ext-config"},
			},
		}
		require.NoError(t, writeElasticKey(t.Context(), cli, extReg, id, ""))
		require.Equal(t, "sha256:verified-image-digest", helperImage)
	})
	for _, op := range []string{"install", "remove", "copy denied"} {
		t.Run(op, func(t *testing.T) {
			var removed, copied, started atomic.Bool
			cli := elasticTestDocker(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case strings.HasSuffix(r.URL.Path, "/containers/create"):
					body, _ := io.ReadAll(r.Body)
					assert.NotContains(t, string(body), key)
					var conf container.CreateRequest
					assert.NoError(t, json.Unmarshal(body, &conf))
					assert.Empty(t, conf.Env)
					assert.Equal(t, "none", string(conf.HostConfig.NetworkMode))
					if assert.Len(t, conf.HostConfig.Mounts, 1) {
						m := conf.HostConfig.Mounts[0]
						assert.Equal(t, mount.TypeVolume, m.Type)
						assert.Equal(t, "managed-config", m.Source)
						assert.Equal(t, "/config", m.Target)
					}
					assert.Contains(t, conf.Cmd, "/config/elastic-"+id+".json")
					_, _ = io.WriteString(w, `{"Id":"helper"}`)
				case strings.HasSuffix(r.URL.Path, "/containers/helper/archive"):
					copied.Store(true)
					assert.Equal(t, "/", r.URL.Query().Get("path"))
					tr := tar.NewReader(r.Body)
					header, err := tr.Next()
					if assert.NoError(t, err) {
						assert.EqualValues(t, 0600, header.Mode)
						assert.True(t, strings.HasPrefix(header.Name, ".elastic-"))
						contents, err := io.ReadAll(tr)
						assert.NoError(t, err)
						assert.JSONEq(t, `{"key":"local-test-key"}`, string(contents))
						_, err = tr.Next()
						assert.ErrorIs(t, err, io.EOF)
					}
					if op == "copy denied" {
						w.WriteHeader(http.StatusForbidden)
					}
				case strings.HasSuffix(r.URL.Path, "/containers/helper/start"):
					started.Store(true)
					w.WriteHeader(http.StatusNoContent)
				case strings.HasSuffix(r.URL.Path, "/containers/helper/wait"):
					_, _ = io.WriteString(w, `{"StatusCode":0}`)
				case r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/containers/helper"):
					removed.Store(true)
					w.WriteHeader(http.StatusNoContent)
				default:
					t.Errorf("unexpected Docker API call %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			})
			value := key
			if op == "remove" {
				value = ""
			}
			err := writeElasticKey(t.Context(), cli, reg, id, value)
			if op == "copy denied" {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, op != "remove", copied.Load())
			require.Equal(t, op != "copy denied", started.Load())
			require.True(t, removed.Load())
		})
	}
}

func TestElasticConnectionCheck(t *testing.T) {
	reg := collectorRegistration{ContainerID: "collector"}
	target := logexport.ElasticTarget{EnvironmentID: 1, Name: "Local", Endpoint: "https://es.example.org", IndexPrefix: "demo", KeyID: uuid.NewString()}
	require.ErrorIs(t, checkElasticConnection(t.Context(), nil, reg, logexport.ElasticTarget{}), logexport.ErrInvalid)
	for _, scenario := range []string{"ok", "failed", "wrong collector", "cancel"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var polls atomic.Int32
			cli := elasticTestDocker(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case strings.HasSuffix(r.URL.Path, "/containers/collector/exec"):
					var opts container.ExecOptions
					assert.NoError(t, json.NewDecoder(r.Body).Decode(&opts))
					assert.False(t, opts.AttachStdout || opts.AttachStderr || opts.AttachStdin || opts.Privileged)
					assert.NotContains(t, strings.Join(opts.Cmd, " "), target.Endpoint)
					assert.Contains(t, strings.Join(opts.Cmd, " "), "vector validate --config-json /dev/stdin")
					body, err := target.CheckConfig()
					assert.NoError(t, err)
					assert.Equal(t, []string{"PORTAINER_ES_CHECK_CONFIG=" + string(body)}, opts.Env)
					assert.Contains(t, string(body), "SECRET[elastic.key]")
					_, _ = io.WriteString(w, `{"Id":"check"}`)
				case strings.HasSuffix(r.URL.Path, "/exec/check/start"):
					var opts container.ExecStartOptions
					assert.NoError(t, json.NewDecoder(r.Body).Decode(&opts))
					assert.True(t, opts.Detach)
				case strings.HasSuffix(r.URL.Path, "/exec/check/json"):
					status := container.ExecInspect{ExecID: "check", ContainerID: "collector", Running: polls.Add(1) == 1}
					switch scenario {
					case "failed":
						status.ExitCode = 78
					case "wrong collector":
						status.ContainerID = "other"
					case "cancel":
						cancel()
					}
					_ = json.NewEncoder(w).Encode(status)
				default:
					t.Errorf("unexpected Docker API call %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			})
			err := checkElasticConnection(ctx, cli, reg, target)
			if scenario == "ok" {
				require.NoError(t, err)
				require.EqualValues(t, 2, polls.Load())
			} else {
				require.Error(t, err)
			}
		})
	}
}
