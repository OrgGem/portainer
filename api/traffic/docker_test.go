package traffic

import (
	"os"
	"testing"

	"github.com/docker/docker/client"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestImages(t *testing.T) {
	if os.Getenv("TEST_TRAFFIC") != "1" {
		t.Skip("uses local disposable Docker containers")
	}
	d, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	require.NoError(t, err)
	defer d.Close()
	e := engine{Client: d, Context: t.Context()}
	p, err := e.resolve(Gateway{Address: "10.0.0.8", Port: 8080}, false)
	require.NoError(t, err)
	defer func() { require.NoError(t, e.cleanup(p)) }()
	rev := Revision{Marker: uuid.NewString()}
	a, err := e.boot(&p, rev, false)
	require.NoError(t, err)
	cfg, _ := Render(rev)
	rev.Marker = uuid.NewString()
	rev.GuardPaths = true
	rev.Routes = []Route{{Host: "demo.test", Path: "/demo", Port: 8080, Source: "1/1/demo", Limit: 2, Window: 10, Methods: "GET,POST", Balance: "roundrobin", Timeout: 30, Check: "/ready"}}
	next, err := Render(rev)
	require.NoError(t, err)
	b, err := e.run(p, job{Current: cfg, Next: next, Marker: rev.Marker, Version: a.Version})
	require.NoError(t, err)
	require.NotEmpty(t, b.Reload)
	require.Equal(t, a.Version+1, b.Version)
	_, err = e.run(p, job{Current: cfg, Next: next, Marker: rev.Marker, Version: a.Version})
	require.Error(t, err)
	require.NoError(t, e.pause(p))
	require.NoError(t, e.start(p.Proxy))
	require.NoError(t, e.start(p.API))
	after, err := e.run(p, job{Current: next, Marker: rev.Marker})
	require.NoError(t, err)
	require.Equal(t, b.Version, after.Version)
}
