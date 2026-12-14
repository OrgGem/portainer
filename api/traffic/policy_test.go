package traffic

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/google/uuid"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/crypto"
	dockerclient "github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/pkg/fips"
	"github.com/stretchr/testify/require"
)

func testCert(t *testing.T) Certificate {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("PORTAINER_TRAFFIC_CERT_DIR", dir)
	dir = filepath.Join(dir, "7")
	require.NoError(t, os.Mkdir(dir, 0700))
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"demo.test"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour)}
	data, err := x509.CreateCertificate(rand.Reader, cert, cert, pub, key)
	require.NoError(t, err)
	priv, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	body := append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: data}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: priv})...)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "site.pem"), body, 0600))
	catalog := certificates(7)
	require.Len(t, catalog, 1)
	require.Empty(t, certificates(8))
	return catalog[0]
}

func testRelease(c Certificate) Revision {
	r := exampleRoute()
	r.Certificate = c.ID
	r.Redirect = true
	r.Header = "X-Region"
	r.HeaderValue = "east"
	r.AccessLog = true
	r.Canary = "7/111/next"
	r.CanaryPort = 8081
	r.CanaryPercent = 25
	r.Limit = 100
	r.Window = 120
	return Revision{Number: 2, Marker: uuid.NewString(), Routes: []Route{r}, HTTPSPort: 18447}
}

func TestPolicy(t *testing.T) {
	c := testCert(t)
	e := engine{ep: &portainer.Endpoint{ID: 7}}
	rev := testRelease(c)
	cfg, err := Render(rev)
	require.NoError(t, err)
	require.Contains(t, cfg, "lt 25")
	require.Contains(t, cfg, "strict-sni")
	require.NotContains(t, cfg, "PRIVATE KEY")
	require.NoError(t, e.stageCertificates(Pair{Gateway: Gateway{HTTPSPort: 18447}}, rev, true))
	rev.Routes[0].Host = "other.test"
	require.Error(t, e.stageCertificates(Pair{Gateway: Gateway{HTTPSPort: 18447}}, rev, true))
	for _, edit := range []func(*Route){
		func(r *Route) { r.Header = "Authorization" },
		func(r *Route) { r.HeaderValue = "x y" },
		func(r *Route) { r.Certificate = "../file" },
		func(r *Route) { r.Canary = "8/111/web" },
		func(r *Route) { r.CanaryPercent = 101 },
	} {
		next := testRelease(c)
		edit(&next.Routes[0])
		_, err = Render(next)
		require.Error(t, err)
	}
}

func TestReleaseImages(t *testing.T) {
	if os.Getenv("TEST_TRAFFIC_RELEASE") != "1" {
		t.Skip("private local integration test")
	}
	cert := testCert(t)
	d, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	require.NoError(t, err)
	defer d.Close()
	ep := &portainer.Endpoint{ID: 7}
	if os.Getenv("TEST_TRAFFIC_AGENT") == "1" {
		// Only use a disposable local Agent with a newly generated controller identity.
		ep.Type = portainer.AgentOnDockerEnvironment
		ep.URL = "tcp://127.0.0.1:19028"
		ep.TLSConfig = portainer.TLSConfiguration{TLS: true, TLSSkipVerify: true}
		fips.InitFIPS(false)
		signer := crypto.NewECDSAService("")
		_, _, err = signer.GenerateKeyPair()
		require.NoError(t, err)
		d, err = dockerclient.NewClientFactory(signer, nil).CreateClient(ep, "", nil)
		require.NoError(t, err)
		defer d.Close()
	}
	e := engine{Client: d, Context: t.Context(), ep: ep}
	p, err := e.resolve(Gateway{Address: "10.0.0.8", Port: 18087, HTTPSPort: 18447}, false)
	require.NoError(t, err)
	// Test on loopback, never on a LAN listener.
	p.Address = "127.0.0.1"
	defer func() { require.NoError(t, e.cleanup(p)) }()
	base := Revision{Marker: uuid.NewString()}
	prev, err := e.boot(&p, base, true)
	require.NoError(t, err)
	rev := testRelease(cert)
	verifyArchive := captureGatewayLogs(t, p.Proxy)
	ctx := t.Context()
	net, err := d.NetworkCreate(ctx, "traffic-release-"+p.Token, network.CreateOptions{})
	require.NoError(t, err)
	defer func() {
		_ = d.NetworkDisconnect(ctx, net.ID, p.Proxy, true)
		require.NoError(t, d.NetworkRemove(ctx, net.ID))
	}()
	for i, name := range []string{"web", "next"} {
		cfg := &container.Config{Image: "python:3.13-alpine", Cmd: []string{"sh", "-ec", "echo " + name + " >/tmp/index.html; exec python -m http.server " + strconv.Itoa(8080+i) + " -d /tmp"}}
		hc := &container.HostConfig{NetworkMode: container.NetworkMode(net.ID)}
		nc := &network.NetworkingConfig{EndpointsConfig: map[string]*network.EndpointSettings{net.ID: {Aliases: []string{alias("7/111/" + name)}}}}
		c, err := d.ContainerCreate(ctx, cfg, hc, nc, nil, "")
		require.NoError(t, err)
		defer func() { require.NoError(t, d.ContainerRemove(ctx, c.ID, container.RemoveOptions{Force: true})) }()
		require.NoError(t, e.start(c.ID))
	}
	require.NoError(t, d.NetworkConnect(ctx, net.ID, p.Proxy, &network.EndpointSettings{}))
	require.NoError(t, e.stageCertificates(p, rev, false))
	before, _ := Render(base)
	after, err := Render(rev)
	require.NoError(t, err)
	report, err := e.run(p, job{Current: before, Next: after, Version: prev.Version, Marker: rev.Marker})
	require.NoError(t, err)
	require.NotEmpty(t, report.Reload)
	pool := x509.NewCertPool()
	bundle, err := os.ReadFile(filepath.Join(certificateDir(7), "site.pem"))
	require.NoError(t, err)
	require.True(t, pool.AppendCertsFromPEM(bundle))
	browser := http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: "demo.test"}}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer browser.CloseIdleConnections()
	for _, tc := range []struct {
		url    string
		status int
	}{{"http://127.0.0.1:18087/", 308}, {"https://127.0.0.1:18447/", 403}} {
		req, _ := http.NewRequest("GET", tc.url, nil)
		req.Host = "demo.test"
		res, err := browser.Do(req)
		require.NoError(t, err)
		res.Body.Close()
		require.Equal(t, tc.status, res.StatusCode)
	}
	r := rev.Routes[0]
	waitReady := func() {
		for range 15 {
			status, err := e.run(p, job{Current: after, Marker: rev.Marker})
			if err == nil && status.Health[backend(r)].Healthy > 0 && status.Health[backend(r)+"_next"].Healthy > 0 {
				return
			}
			time.Sleep(time.Second)
		}
		t.Fatal("backend unavailable")
	}
	request := func() (int, string) {
		req, _ := http.NewRequest("GET", "https://127.0.0.1:18447/?trace=omit", nil)
		req.Host = "demo.test"
		req.Header.Set("X-Region", "east")
		res, err := browser.Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		require.Equal(t, rev.Routes[0].Certificate, fmt.Sprintf("%x", sha256.Sum256(res.TLS.PeerCertificates[0].Raw)))
		body, err := io.ReadAll(res.Body)
		require.NoError(t, err)
		return res.StatusCode, strings.TrimSpace(string(body))
	}
	waitReady()
	counts := map[string]int{}
	for range 100 {
		status, body := request()
		require.Equal(t, 200, status)
		counts[body]++
	}
	t.Logf("split %v", counts)
	require.InDelta(t, 25, counts["next"], 18)
	code, _ := request()
	require.Equal(t, 429, code)
	verifyArchive()
	logs, err := d.ContainerLogs(ctx, p.Proxy, container.LogsOptions{ShowStdout: true, Tail: "20"})
	require.NoError(t, err)
	var buf bytes.Buffer
	_, err = stdcopy.StdCopy(&buf, io.Discard, logs)
	logs.Close()
	require.NoError(t, err)
	require.NotContains(t, buf.String(), "trace=omit")
	require.Contains(t, buf.String(), "client_ip")
	var fields map[string]any
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		require.NoError(t, json.Unmarshal([]byte(line), &fields), line)
		require.Equal(t, "/", fields["path"])
		require.NotEmpty(t, fields["client_ip"])
	}
	oldDir := certificateDir(7)
	renewed := testCert(t)
	newBundle, err := os.ReadFile(filepath.Join(certificateDir(7), "site.pem"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(oldDir, "renewed.pem"), newBundle, 0600))
	t.Setenv("PORTAINER_TRAFFIC_CERT_DIR", filepath.Dir(oldDir))
	require.True(t, pool.AppendCertsFromPEM(newBundle))
	for _, percent := range []int{100, 0} {
		rev.Routes[0].Certificate = map[int]string{100: renewed.ID, 0: cert.ID}[percent]
		require.NoError(t, e.stageCertificates(p, rev, false))
		browser.CloseIdleConnections()
		rev.Routes[0].CanaryPercent = percent
		rev.Routes[0].Limit = 0
		rev.Marker = uuid.NewString()
		next, err := Render(rev)
		require.NoError(t, err)
		report, err = e.run(p, job{Current: after, Next: next, Version: report.Version, Marker: rev.Marker})
		require.NoError(t, err)
		after = next
		waitReady()
		for range 5 {
			code, body := request()
			require.Equal(t, 200, code)
			require.Equal(t, map[int]string{100: "next", 0: "web"}[percent], body)
		}
	}
	_, err = e.run(p, job{Current: after, Next: before, Version: report.Version, Marker: base.Marker})
	require.NoError(t, err)
}
