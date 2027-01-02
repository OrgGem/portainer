// Package imagesync copies Docker images from one host straight to another.
// The Portainer Server and the Companion Agent share it, so it talks to the
// Docker Engine API with the standard library only.
package imagesync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/portainer/portainer/pkg/libhttp/ssrf"

	"github.com/segmentio/encoding/json"
)

// Engine reaches one Docker daemon, over its local socket or through an Agent.
type Engine struct {
	Client *http.Client
	Base   string
	Header http.Header
	// Local daemons can be read twice at no cost to the network.
	Local bool
}

// Local returns the daemon behind a unix socket.
func Local(socket string) *Engine {
	return &Engine{
		Base:   "http://docker",
		Local:  true,
		Client: &http.Client{Transport: socketTransport(socket)},
	}
}

func socketTransport(socket string) *http.Transport {
	// The Docker socket of this host, not an address anyone chose.
	transport := ssrf.NewInternalTransport(nil) //nolint:gocritic
	transport.Proxy = nil
	transport.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) { //nolint:gocritic
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}
	return transport
}

// Info is what a transfer needs to know about a daemon.
type Info struct {
	Architecture string
	OSType       string
	DriverStatus [][2]string
	Swarm        struct{ LocalNodeState string }
}

// Classic reports the graph driver store. Only there is a layer identified by
// its uncompressed content, so that a load can do without layers it holds. The
// containerd store loads such an image too, but may leave it incomplete.
func (i Info) Classic() bool {
	for _, status := range i.DriverStatus {
		if strings.Contains(status[1], "io.containerd.snapshotter") {
			return false
		}
	}
	return true
}

// Arch is the daemon architecture in the names images use.
func (i Info) Arch() string {
	switch i.Architecture {
	case "x86_64":
		return "amd64"
	case "aarch64":
		return "arm64"
	case "armv7l", "armv6l":
		return "arm"
	}
	return i.Architecture
}

// Image is the part of an image inspection that a transfer compares.
type Image struct {
	ID           string `json:"Id"`
	RepoTags     []string
	Created      string
	Architecture string
	Os           string
	Variant      string
	Size         int64
	RootFS       struct{ Layers []string }
	Config       json.RawMessage
}

// imageConfig is what an image itself configures. Docker versions answer an
// inspection with different sets of other, empty fields around these.
type imageConfig struct {
	User         string            `json:",omitempty"`
	ExposedPorts map[string]any    `json:",omitempty"`
	Env          []string          `json:",omitempty"`
	Entrypoint   []string          `json:",omitempty"`
	Cmd          []string          `json:",omitempty"`
	Volumes      map[string]any    `json:",omitempty"`
	WorkingDir   string            `json:",omitempty"`
	Labels       map[string]string `json:",omitempty"`
	StopSignal   string            `json:",omitempty"`
	OnBuild      []string          `json:",omitempty"`
	Shell        []string          `json:",omitempty"`
	Healthcheck  *struct {
		Test          []string `json:",omitempty"`
		Interval      int64    `json:",omitempty"`
		Timeout       int64    `json:",omitempty"`
		StartPeriod   int64    `json:",omitempty"`
		StartInterval int64    `json:",omitempty"`
		Retries       int      `json:",omitempty"`
	} `json:",omitempty"`
}

// Identity is equal for the same image on two daemons. IDs are not: the classic
// and containerd stores number the same image differently.
func (i *Image) Identity() string {
	var config imageConfig
	_ = json.Unmarshal(i.Config, &config)
	// An image without a creation time is reported in more than one way.
	created := i.Created
	if at, err := time.Parse(time.RFC3339Nano, created); err == nil && at.IsZero() {
		created = ""
	}
	// Marshalling a map sorts its keys.
	data, _ := json.Marshal([]any{i.Os, i.Architecture, created, i.RootFS.Layers, config})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// RunsOn reports whether the daemon's processor can run the image.
func (i *Image) RunsOn(info Info) bool {
	if info.OSType != "" && i.Os != info.OSType {
		return false
	}
	if i.Architecture != info.Arch() {
		return false
	}
	// An ARM image needs at least its own version of the instruction set.
	host := map[string]string{"armv6l": "v6", "armv7l": "v7"}[info.Architecture]
	return host == "" || i.Variant == "" || i.Variant <= host
}

// SharedLayers counts the leading layers of image that one of the others
// already has. A layer is only reusable together with everything below it.
func SharedLayers(image *Image, others []Image) int {
	shared := 0
	for _, other := range others {
		n := 0
		for n < len(image.RootFS.Layers) && n < len(other.RootFS.Layers) && image.RootFS.Layers[n] == other.RootFS.Layers[n] {
			n++
		}
		shared = max(shared, n)
	}
	return shared
}

var errNotFound = errors.New("not found")

// requestTimeout bounds the questions asked of a daemon or an Agent, so that a
// hung one does not hold up everything else. Image streams are not bounded.
const requestTimeout = time.Minute

const tarContent = "application/x-tar"

func (e *Engine) do(ctx context.Context, method, path string, query url.Values, body io.Reader, contentType string) (*http.Response, error) {
	address := strings.TrimSuffix(e.Base, "/") + path
	if len(query) > 0 {
		address += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, address, body)
	if err != nil {
		return nil, err
	}
	maps.Copy(req.Header, e.Header)
	if body != nil {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := e.Client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < http.StatusMultipleChoices {
		return resp, nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return nil, errNotFound
	}
	// Only an Agent says this, of a transfer it does not know.
	if resp.StatusCode == http.StatusGone {
		return nil, ErrForgotten
	}
	// Docker explains itself in Message, the image sync endpoints in Error.
	var failure struct{ Message, Error string }
	_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&failure)
	if failure.Error != "" {
		return nil, fmt.Errorf("the Agent answered %d %s", resp.StatusCode, failure.Error)
	}
	return nil, fmt.Errorf("Docker answered %d %s", resp.StatusCode, failure.Message)
}

func (e *Engine) get(ctx context.Context, path string, query url.Values, out any) error {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	resp, err := e.do(ctx, http.MethodGet, path, query, nil, "")
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	return json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(out)
}

// Info describes the daemon.
func (e *Engine) Info(ctx context.Context) (info Info, err error) {
	err = e.get(ctx, "/info", nil, &info)
	return info, err
}

// Image inspects one image, or returns nil when the daemon does not have it.
func (e *Engine) Image(ctx context.Context, reference string) (*Image, error) {
	var image Image
	err := e.get(ctx, "/images/"+reference+"/json", nil, &image)
	if errors.Is(err, errNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &image, nil
}

// Images inspects every image of the daemon.
func (e *Engine) Images(ctx context.Context) ([]Image, error) {
	var list []struct{ Id string }
	if err := e.get(ctx, "/images/json", nil, &list); err != nil {
		return nil, err
	}
	images := make([]Image, 0, len(list))
	for _, item := range list {
		image, err := e.Image(ctx, item.Id)
		if err != nil {
			return nil, err
		}
		if image != nil {
			images = append(images, *image)
		}
	}
	return images, nil
}

// Export streams `docker save` of the references.
func (e *Engine) Export(ctx context.Context, references []string) (io.ReadCloser, error) {
	resp, err := e.do(ctx, http.MethodGet, "/images/get", url.Values{"names": references}, nil, "")
	if err != nil {
		return nil, fmt.Errorf("cannot export the image: %w", err)
	}
	return resp.Body, nil
}

// Load runs `docker load` on the stream.
func (e *Engine) Load(ctx context.Context, stream io.Reader) error {
	resp, err := e.do(ctx, http.MethodPost, "/images/load", url.Values{"quiet": {"1"}}, stream, tarContent)
	if err != nil {
		return fmt.Errorf("cannot load the image: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	decoder := json.NewDecoder(resp.Body)
	for {
		var message struct{ Error string }
		if err := decoder.Decode(&message); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return fmt.Errorf("cannot load the image: %w", err)
		}
		if message.Error != "" {
			return errors.New("cannot load the image: " + message.Error)
		}
	}
}

// Tag names an image the daemon already has.
func (e *Engine) Tag(ctx context.Context, id, reference string) error {
	repository, tag := reference, "latest"
	if i := strings.LastIndex(reference, ":"); i > strings.LastIndex(reference, "/") {
		repository, tag = reference[:i], reference[i+1:]
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	resp, err := e.do(ctx, http.MethodPost, "/images/"+id+"/tag", url.Values{"repo": {repository}, "tag": {tag}}, nil, "")
	if err != nil {
		return fmt.Errorf("cannot tag the image: %w", err)
	}
	return resp.Body.Close()
}
