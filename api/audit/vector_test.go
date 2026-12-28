package audit

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/portainer/portainer/api/authlog"
	"github.com/stretchr/testify/require"
)

type testVectorStore struct {
	mu      sync.Mutex
	rows    []Event
	expired uint64
}

func (s *testVectorStore) append(events ...Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range events {
		e.Seq = uint64(len(s.rows) + 1)
		if e.Timestamp == 0 {
			e.Timestamp = time.Now().Unix()
		}
		e.SchemaVersion = 1
		s.rows = append(s.rows, e)
	}
}
func (s *testVectorStore) StoreID() string { return "fixture" }
func (s *testVectorStore) Tail(source string) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if source == "authentication" {
		return 0
	}
	return uint64(len(s.rows))
}
func (s *testVectorStore) ReplayStart(context.Context, string, int64) (uint64, error) { return 0, nil }
func (s *testVectorStore) VectorBatch(ctx context.Context, source string, after uint64, limit int) ([]Event, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	start := max(after, s.expired)
	return s.rows[start:min(int(start)+limit, len(s.rows))], start > after, nil
}

func issueVectorCert(t *testing.T, ca *x509.Certificate, key *ecdsa.PrivateKey, usage x509.ExtKeyUsage) ([]byte, []byte) {
	t.Helper()
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	cert := &x509.Certificate{
		SerialNumber: big.NewInt(int64(usage + 2)), Subject: pkix.Name{CommonName: "Audit fixture"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		ExtKeyUsage: []x509.ExtKeyUsage{usage}, KeyUsage: x509.KeyUsageDigitalSignature, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, ca, &private.PublicKey, key)
	require.NoError(t, err)
	k, err := x509.MarshalECPrivateKey(private)
	require.NoError(t, err)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: k})
}

func vectorFixture(t *testing.T, endpoint string) (Destination, string, *tls.Config) {
	t.Helper()
	dir := t.TempDir()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	ca := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Audit fixture CA"}, IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, ca, ca, &key.PublicKey, key)
	require.NoError(t, err)
	rootPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	roots := x509.NewCertPool()
	require.True(t, roots.AppendCertsFromPEM(rootPEM))
	client, clientKey := issueVectorCert(t, ca, key, x509.ExtKeyUsageClientAuth)
	server, serverKey := issueVectorCert(t, ca, key, x509.ExtKeyUsageServerAuth)
	pair, err := tls.X509KeyPair(server, serverKey)
	require.NoError(t, err)
	require.NoError(t, os.Mkdir(filepath.Join(dir, "private"), 0700))
	for name, data := range map[string][]byte{
		"private/url": []byte(endpoint), "private/scope": []byte("dedicated:0\n"),
		"private/ca.pem": rootPEM, "private/client.pem": client, "private/client.key": clientKey,
		"clients.pem": rootPEM, "server.pem": server, "server.key": serverKey,
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), data, 0600))
	}
	d := Destination{ID: "prod", Name: "Production", Profile: "private", URL: endpoint, Enabled: true, Mode: "dedicated", Categories: []string{"stack"}, HideIP: true}
	return d, dir, &tls.Config{Certificates: []tls.Certificate{pair}, ClientCAs: roots, ClientAuth: tls.RequireAndVerifyClientCert, MinVersion: tls.VersionTLS12}
}

func startVectorServer(t *testing.T, h http.HandlerFunc) (Destination, *Forwarder, *testVectorStore) {
	t.Helper()
	s := httptest.NewUnstartedServer(h)
	d, dir, cfg := vectorFixture(t, "https://"+s.Listener.Addr().String()+"/audit")
	s.TLS = cfg
	s.StartTLS()
	t.Cleanup(s.Close)
	store := new(testVectorStore)
	f := NewForwarder(t.TempDir(), store)
	f.profiles = dir
	require.NoError(t, f.Validate([]Destination{d}))
	return d, f, store
}

func TestAuditVectorScopes(t *testing.T) {
	d, f, _ := startVectorServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://not-sent.invalid/", http.StatusTemporaryRedirect)
	})
	for _, target := range []string{"http://vector/audit", "https://vector/audit?a=secret", "https://user:pass@vector/audit", "https://vector:0/audit", "https://vector/audit#secret", "https://vector/%61udit"} {
		bad := d
		bad.URL = target
		require.Error(t, bad.validate())
	}
	bad := d
	bad.URL = "https://other/audit"
	_, err := f.Test(t.Context(), bad)
	require.ErrorIs(t, err, errProfile)
	bad = d
	bad.Profile = "../private"
	require.Error(t, bad.validate())
	bad = d
	bad.EnvironmentID = 2
	bad.Authentication = true
	require.Error(t, bad.validate())
	bad.Authentication = false
	bad.Mode = "managed"
	require.ErrorIs(t, f.Validate([]Destination{bad}), errProfile)
	require.NoError(t, os.WriteFile(filepath.Join(f.profiles, "private", "scope"), []byte("managed:2"), 0600))
	require.ErrorIs(t, f.Validate([]Destination{bad}), errRegistration)
	f.SetCollectorCheck(func(Destination) error { return nil })
	require.NoError(t, f.Validate([]Destination{bad}))
	_, err = f.Test(t.Context(), bad)
	require.ErrorContains(t, err, "307")
	require.NoError(t, os.Chmod(filepath.Join(f.profiles, "private", "client.key"), 0644))
	require.ErrorIs(t, f.Validate([]Destination{bad}), errProfile)
	require.Error(t, f.Validate([]Destination{d, d, d}))
}

func TestAuditVectorDeliveryAndReplay(t *testing.T) {
	seen := make(chan Event, 10)
	d, f, store := startVectorServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/audit" || len(r.TLS.VerifiedChains) == 0 {
			w.WriteHeader(401)
			return
		}
		decoder := json.NewDecoder(r.Body)
		for decoder.More() {
			var e Event
			if decoder.Decode(&e) != nil {
				w.WriteHeader(422)
				return
			}
			seen <- e
		}
		w.WriteHeader(200)
	})
	store.append(Event{ID: "before", Category: "stack"})
	f.Apply([]Destination{d})
	store.append(Event{ID: "filtered", Category: "security"}, Event{ID: "one", Category: "stack", Origin: "192.0.2.1"})
	ctx, cancel := context.WithCancel(t.Context())
	f.Start(ctx)
	require.Eventually(t, func() bool { return f.Checkpoint(d.ID, "activity") == 3 }, 4*time.Second, 20*time.Millisecond)
	cancel()
	f.workers.Wait()
	require.Len(t, seen, 1)
	got := <-seen
	require.Equal(t, "one", got.ID)
	require.Empty(t, got.Origin)
	require.Equal(t, vectorAccepted, f.Status()[0].State)

	store.append(Event{ID: "duringRestart", Category: "stack"})
	restarted := NewForwarder(f.dir, store)
	restarted.profiles = f.profiles
	restarted.Apply([]Destination{d})
	restarted.Start(t.Context())
	require.Eventually(t, func() bool { return restarted.Checkpoint(d.ID, "activity") == 4 }, 4*time.Second, 20*time.Millisecond)
	require.Len(t, seen, 1)
	require.Equal(t, "duringRestart", (<-seen).ID)
	job, err := restarted.Replay(d.ID, time.Now().Unix()-60, time.Now().Unix()+1)
	require.NoError(t, err)
	require.Eventually(t, func() bool { j, _ := restarted.Job(job.ID); return j.State == "Completed" && j.Sent == 3 }, 4*time.Second, 20*time.Millisecond)
	require.Equal(t, uint64(4), restarted.Checkpoint(d.ID, "activity"))
	require.Len(t, seen, 3)
	require.Equal(t, "before", (<-seen).ID)

	d.Categories = []string{"security"}
	store.append(Event{ID: "old", Category: "security"})
	restarted.Apply([]Destination{d})
	require.Equal(t, uint64(5), restarted.Checkpoint(d.ID, "activity"))
	require.True(t, restarted.Status()[0].Gap)
	restarted.Apply(nil)
}

func TestAuditVectorRetryAndRejection(t *testing.T) {
	var n atomic.Int32
	d, f, store := startVectorServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch n.Add(1) {
		case 1:
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(429)
		case 2, 3:
			w.WriteHeader(422)
		default:
			w.WriteHeader(200)
		}
	})
	f.Apply([]Destination{d})
	store.append(Event{ID: "rejected", Category: "stack"}, Event{ID: "ok", Category: "stack"})
	f.Start(t.Context())
	require.Eventually(t, func() bool { return f.Status()[0].State == "Retrying" }, time.Second, 10*time.Millisecond)
	require.Zero(t, f.Checkpoint(d.ID, "activity"))
	require.Eventually(t, func() bool { return f.Checkpoint(d.ID, "activity") == 2 }, 6*time.Second, 20*time.Millisecond)
	status := f.Status()[0]
	require.True(t, status.Gap)
	require.Equal(t, uint64(1), status.Rejected)
	require.Equal(t, uint64(1), status.Sent)
	f.Apply(nil)
}

func TestAuditVectorDeniedAndCheckpointError(t *testing.T) {
	d, f, store := startVectorServer(t, func(w http.ResponseWriter, r *http.Request) { http.Error(w, "secret", 403) })
	f.Apply([]Destination{d})
	store.append(Event{ID: "sensitive", Category: "stack"})
	f.Start(t.Context())
	require.Eventually(t, func() bool { return f.Status()[0].Paused }, 3*time.Second, 10*time.Millisecond)
	require.NotContains(t, f.Status()[0].LastError, "secret")
	require.Zero(t, f.Checkpoint(d.ID, "activity"))
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, vectorCheckpointFile), []byte("{"), 0600))
	f.Apply([]Destination{d})
	require.Equal(t, errCheckpoint.Error(), f.Status()[0].LastError)
	require.Zero(t, f.Checkpoint(d.ID, "activity"))
	f.Apply(nil)
}

func TestAuditVectorBatch(t *testing.T) {
	d := Destination{EnvironmentID: 10, Categories: []string{"stack"}}
	rows := []Event{{Category: "security", EnvironmentID: 10, Seq: 1}, {Category: "stack", EnvironmentID: 11, Seq: 2}}
	for i := 3; i <= 100; i++ {
		rows = append(rows, Event{ID: NewID(), Category: "stack", EnvironmentID: 10, Seq: uint64(i), TargetName: strings.Repeat("x", 3700)})
	}
	data, last, n := vectorBody(d, rows, "activity", 100, nil)
	require.LessOrEqual(t, len(data), vectorMaxBytes)
	require.Less(t, n, 98)
	require.Equal(t, uint64(n+2), last)
	require.Equal(t, n, bytes.Count(data, []byte("\n")))
}

func TestAuditVectorBinary(t *testing.T) {
	bin := os.Getenv("TEST_VECTOR_BINARY")
	if bin == "" {
		t.Skip("set TEST_VECTOR_BINARY to Vector 0.63")
	}
	dir := "../../deploy/standalone/audit-vector/"
	for _, file := range []string{"elasticsearch", "loki", "s3"} {
		cmd := exec.CommandContext(t.Context(), bin, "validate", "--no-environment", dir+"receiver.yaml", dir+file+".yaml")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close())
	d, profiles, _ := vectorFixture(t, "https://"+addr+"/audit")
	f := NewForwarder(t.TempDir(), &testVectorStore{})
	f.profiles = profiles
	body, err := os.ReadFile(dir + "receiver.yaml")
	require.NoError(t, err)
	text := strings.NewReplacer("/etc/audit", profiles, "0.0.0.0:8688", addr, "/var/lib/vector", f.dir).Replace(string(body))
	file := filepath.Join(f.dir, "receiver.yaml")
	output := filepath.Join(f.dir, "audit.log")
	text += fmt.Sprintf("\nsinks:\n  fixture:\n    type: file\n    idle_timeout_secs: 1\n    acknowledgements:\n      enabled: true\n    inputs: [audit_v1]\n    path: %s\n    encoding:\n      codec: json\n", output)
	require.NoError(t, os.WriteFile(file, []byte(text), 0600))
	ctx, cancel := context.WithCancel(t.Context())
	cmd := exec.CommandContext(ctx, bin, "--config", file, "--threads", "1")
	var logs bytes.Buffer
	cmd.Stdout = &logs
	cmd.Stderr = &logs
	require.NoError(t, cmd.Start())
	defer func() {
		cancel()
		_ = cmd.Wait()
		if t.Failed() {
			t.Log(logs.String())
		}
	}()
	require.Eventually(t, func() bool {
		conn, err := net.DialTimeout("tcp", addr, 500*time.Millisecond)
		if err != nil {
			return false
		}
		_ = conn.Close()
		return true
	}, 90*time.Second, 200*time.Millisecond)
	v, err := f.Test(ctx, d)
	require.NoError(t, err)
	require.Equal(t, vectorAccepted, v.State)
	cfg, err := f.profile(d)
	require.NoError(t, err)
	cfg.Certificates = nil
	c := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{TLSClientConfig: cfg}}
	res, err := c.Post(d.URL, "application/x-ndjson", strings.NewReader("{}\n"))
	if err == nil {
		res.Body.Close()
		require.NotEqual(t, 200, res.StatusCode, "receiver accepted unauthenticated writes")
	}
	c.CloseIdleConnections()
	require.Eventually(t, func() bool { data, _ := os.ReadFile(output); return bytes.Contains(data, []byte("vector.test")) }, 5*time.Second, 100*time.Millisecond)
}

// Model a day of queued events at one event per minute. The receiver is
// offline while the clock advances. This is not a wall-clock soak test.
func TestAuditVectorOutageAndRetention(t *testing.T) {
	for _, expired := range []uint64{0, 600} {
		t.Run(fmt.Sprintf("expired_%d", expired), func(t *testing.T) {
			const daily = 1440
			var online atomic.Bool
			received := make(chan string, daily*2)
			d, f, store := startVectorServer(t, func(w http.ResponseWriter, r *http.Request) {
				if !online.Load() {
					w.WriteHeader(503)
					return
				}
				decoder := json.NewDecoder(r.Body)
				for decoder.More() {
					var e Event
					if decoder.Decode(&e) != nil {
						w.WriteHeader(400)
						return
					}
					received <- e.ID
				}
				w.WriteHeader(200)
			})
			f.Apply([]Destination{d})
			for i := 0; i < daily; i++ {
				store.append(Event{ID: fmt.Sprint(i), Timestamp: time.Now().Unix() - int64(daily-i)*60, Category: "stack"})
			}
			f.Start(t.Context())
			defer f.Stop()
			require.Eventually(t, func() bool { return f.Status()[0].State == "Retrying" }, 5*time.Second, 20*time.Millisecond)
			require.Zero(t, f.Checkpoint(d.ID, "activity"))
			store.mu.Lock()
			store.expired = expired
			store.mu.Unlock()
			online.Store(true)
			require.Eventually(t, func() bool { return f.Checkpoint(d.ID, "activity") == daily }, 30*time.Second, 50*time.Millisecond)
			require.Equal(t, expired != 0, f.Status()[0].Gap)
			require.Len(t, received, daily-int(expired))
			for i := expired; i < daily; i++ {
				require.Equal(t, fmt.Sprint(i), <-received)
			}
		})
	}
}

func TestAuditVectorAuthenticationCutover(t *testing.T) {
	seen := make(chan Event, 4)
	d, fixture, _ := startVectorServer(t, func(w http.ResponseWriter, r *http.Request) {
		decoder := json.NewDecoder(r.Body)
		for decoder.More() {
			var e Event
			if decoder.Decode(&e) != nil {
				w.WriteHeader(400)
				return
			}
			seen <- e
		}
		w.WriteHeader(200)
	})
	d.Authentication = true
	d.Categories = nil
	dir := t.TempDir()
	auth := authlog.NewStore(dir)
	journal, err := Open(t.Context(), filepath.Join(dir, "logs", "audit"), Defaults(), auth)
	require.NoError(t, err)
	defer journal.Close()
	f := NewForwarder(filepath.Join(dir, "logs", "audit"), journal)
	f.profiles = fixture.profiles
	previous := authlog.Event{ID: "old", Type: authlog.Success, Context: authlog.Internal, StatusCode: 200, Origin: "192.0.2.10"}
	require.NoError(t, auth.Append(previous))
	f.Apply([]Destination{d})
	require.Equal(t, auth.Tail(), f.Checkpoint(d.ID, "authentication"))
	previous.ID = "new"
	require.NoError(t, auth.Append(previous))
	f.Start(t.Context())
	defer f.Stop()
	require.Eventually(t, func() bool { return f.Checkpoint(d.ID, "authentication") == auth.Tail() }, 6*time.Second, 20*time.Millisecond)
	require.Len(t, seen, 1)
	record := <-seen
	require.Equal(t, "new", record.ID)
	require.Equal(t, "login", record.Action)
	require.Empty(t, record.Origin)
}

func TestAuditVectorReplayUsesPreviewBounds(t *testing.T) {
	d := Destination{Categories: []string{"stack"}}
	events := []Event{
		{Category: "stack", Seq: 1, Timestamp: 99},
		{Category: "stack", Seq: 2, Timestamp: 100},
		{Category: "stack", Seq: 3, Timestamp: 101},
	}
	data, last, n := vectorBody(d, events, "activity", 3, &ReplayJob{From: 100, To: 101})
	require.Equal(t, uint64(3), last)
	require.Equal(t, 1, n)
	require.Contains(t, string(data), `"timestamp":100`)
}
