package audit

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Destination never holds credentials. Profiles are provisioned by a host
// operator, not by an API client. Even a test must match the allowlisted URL,
// scope and private trust anchor before making a network request.
type Destination struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Enabled        bool     `json:"enabled"`
	URL            string   `json:"url"`
	Mode           string   `json:"mode"`
	Profile        string   `json:"profile"`
	EnvironmentID  int      `json:"environmentId"`
	Categories     []string `json:"categories"`
	Authentication bool     `json:"authentication"`
	HideIP         bool     `json:"hideIP"`
}

type VectorTest struct {
	State string `json:"state"`
}

var (
	vectorSlug      = regexp.MustCompile(`^[a-z0-9-]{1,40}$`)
	vectorHost      = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.-]*$`)
	errDestination  = errors.New("invalid audit destination, URL or scope")
	errProfile      = errors.New("check the Vector profile URL, scope and mTLS files")
	errRegistration = errors.New("a matching synced collector with an isolated receiver is required")
)

func (d Destination) validate() error {
	if !vectorSlug.MatchString(d.ID) || !vectorSlug.MatchString(d.Profile) || len(d.Name) > 80 || strings.TrimSpace(d.Name) == "" ||
		strings.ContainsAny(d.Name, "\r\n\t") || len(d.URL) > 512 || d.EnvironmentID < 0 || len(d.Categories) > len(categories) {
		return errDestination
	}
	switch d.Mode {
	case "dedicated":
	case "managed", "external":
		if d.EnvironmentID == 0 {
			return errDestination
		}
	default:
		return errDestination
	}
	if d.Authentication && d.EnvironmentID != 0 || !d.Authentication && len(d.Categories) == 0 {
		return errDestination
	}
	seen := map[string]bool{}
	for _, cat := range d.Categories {
		if !ValidCategory(cat) || seen[cat] {
			return errDestination
		}
		seen[cat] = true
	}
	u, err := url.Parse(d.URL)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" || u.Path != "/audit" || d.URL != "https://"+u.Host+"/audit" ||
		strings.HasSuffix(u.Host, ":") || !vectorHost.MatchString(u.Hostname()) && net.ParseIP(u.Hostname()) == nil {
		return errDestination
	}
	if u.Port() != "" {
		port, err := strconv.ParseUint(u.Port(), 10, 16)
		if err != nil || port == 0 {
			return errDestination
		}
	}
	return nil
}

func (f *Forwarder) Validate(destinations []Destination) error {
	if len(destinations) > 2 {
		return errors.New("at most two audit destinations are supported")
	}
	seen := map[string]bool{}
	for _, d := range destinations {
		if seen[d.ID] || seen[d.URL] {
			return errors.New("duplicate Vector destination")
		}
		seen[d.ID], seen[d.URL] = true, true
		if err := d.validate(); err != nil {
			return err
		}
		if d.Enabled {
			if _, err := f.profile(d); err != nil {
				return err
			}
			if err := f.registered(d); err != nil {
				return err
			}
		}
	}
	return nil
}

func vectorProfileRoot() string {
	if dir := os.Getenv("PORTAINER_AUDIT_VECTOR_PROFILES"); dir != "" {
		return dir
	}
	return "/run/secrets/portainer-audit-vector"
}

func readVectorFile(root *os.Root, name string, maxBytes int64, private bool) ([]byte, error) {
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxBytes || private && info.Mode().Perm()&0077 != 0 {
		return nil, errProfile
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, errProfile
	}
	defer file.Close()
	current, err := file.Stat()
	if err != nil || !os.SameFile(info, current) || !current.Mode().IsRegular() || private && current.Mode().Perm()&0077 != 0 {
		return nil, errProfile
	}
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil || len(data) == 0 || int64(len(data)) > maxBytes {
		return nil, errProfile
	}
	return data, nil
}

func (f *Forwarder) profile(d Destination) (*tls.Config, error) {
	if !filepath.IsAbs(f.profiles) || !vectorSlug.MatchString(d.Profile) {
		return nil, errProfile
	}
	base, err := os.OpenRoot(f.profiles)
	if err != nil {
		return nil, errProfile
	}
	defer base.Close()
	dir, err := base.OpenRoot(d.Profile)
	if err != nil {
		return nil, errProfile
	}
	defer dir.Close()
	target, err := readVectorFile(dir, "url", 1024, false)
	if err != nil || strings.TrimSpace(string(target)) != d.URL {
		return nil, errProfile
	}
	scope, err := readVectorFile(dir, "scope", 128, false)
	if err != nil || strings.TrimSpace(string(scope)) != fmt.Sprintf("%s:%d", d.Mode, d.EnvironmentID) {
		return nil, errProfile
	}
	ca, err := readVectorFile(dir, "ca.pem", 128<<10, false)
	roots := x509.NewCertPool()
	if err != nil || !roots.AppendCertsFromPEM(ca) {
		return nil, errProfile
	}
	cert, err := readVectorFile(dir, "client.pem", 128<<10, false)
	if err != nil {
		return nil, errProfile
	}
	key, err := readVectorFile(dir, "client.key", 64<<10, true)
	if err != nil {
		return nil, errProfile
	}
	defer clear(key)
	pair, err := tls.X509KeyPair(cert, key)
	if err != nil {
		return nil, errProfile
	}
	return &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots, Certificates: []tls.Certificate{pair}}, nil
}

func (f *Forwarder) registered(d Destination) error {
	if d.Mode == "dedicated" {
		return nil
	}
	f.mu.Lock()
	check := f.collector
	f.mu.Unlock()
	if check == nil || check(d) != nil {
		return errRegistration
	}
	return nil
}

// A fresh client is built when the operator rotates a profile. Never forward
// client certificates via redirects, a proxy or a different root of trust.
func (f *Forwarder) client(d Destination) (*http.Client, error) {
	cfg, err := f.profile(d)
	if err != nil {
		return nil, err
	}
	if err := f.registered(d); err != nil {
		return nil, err
	}
	return &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: cfg,
			DialContext:     (&net.Dialer{Timeout: 4 * time.Second}).DialContext,
			MaxConnsPerHost: 1, MaxIdleConnsPerHost: 1, IdleConnTimeout: 20 * time.Second,
			TLSHandshakeTimeout: 4 * time.Second, MaxResponseHeaderBytes: 16 << 10, DisableCompression: true,
		},
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}

type vectorResponse struct {
	code  int
	retry time.Duration
	err   error
}

func postVector(ctx context.Context, c *http.Client, d Destination, body []byte) vectorResponse {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.URL, bytes.NewReader(body))
	if err != nil {
		return vectorResponse{err: errDestination}
	}
	req.Header.Set("Content-Type", "application/x-ndjson")
	res, err := c.Do(req)
	if err != nil {
		return vectorResponse{err: errors.New("Vector TLS or connection failed")}
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
	// The isolated receiver is configured to return 200 on acceptance. A
	// response from a redirect, auth gateway or incomplete request is not an ACK.
	if res.StatusCode == http.StatusOK {
		return vectorResponse{}
	}
	result := vectorResponse{code: res.StatusCode, err: fmt.Errorf("Vector returned HTTP %d", res.StatusCode)}
	if raw := res.Header.Get("Retry-After"); raw != "" {
		if sec, err := strconv.ParseUint(raw, 10, 32); err == nil {
			result.retry = time.Duration(sec) * time.Second
		} else if at, err := http.ParseTime(raw); err == nil {
			result.retry = time.Until(at)
		}
	}
	return result
}

const vectorAccepted = "Accepted by Vector"

func (f *Forwarder) Test(ctx context.Context, d Destination) (VectorTest, error) {
	if err := d.validate(); err != nil {
		return VectorTest{}, err
	}
	select {
	case f.test <- struct{}{}:
		defer func() { <-f.test }()
	default:
		return VectorTest{}, errors.New("a Vector test is in progress")
	}
	c, err := f.client(d)
	if err != nil {
		return VectorTest{}, err
	}
	defer c.CloseIdleConnections()
	e := Event{Actor: Actor{Type: "system"}, Category: "audit", Action: "vector.test", EnvironmentID: d.EnvironmentID, Result: "succeeded", SchemaVersion: 1, Timestamp: time.Now().Unix(), ID: NewID()}
	body, err := json.Marshal(e)
	if err != nil {
		return VectorTest{}, errDestination
	}
	if res := postVector(ctx, c, d, append(body, '\n')); res.err != nil {
		return VectorTest{}, res.err
	}
	return VectorTest{State: vectorAccepted}, nil
}
