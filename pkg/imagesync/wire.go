package imagesync

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/portainer/portainer/api/crypto"
	"github.com/portainer/portainer/api/logs"
	"github.com/portainer/portainer/pkg/libhttp/ssrf"

	"github.com/segmentio/encoding/json"
)

// Route is the prefix of the Agent endpoints.
const Route = "/host/image-sync"

// Version changes when the Server and the Agent stop understanding each other.
const Version = 1

const (
	StateWaiting = "waiting"
	StateRunning = "running"
	StateDone    = "done"
	StateFailed  = "failed"
)

// Ticket lets one stream in: the destination keeps only the token's digest.
type Ticket struct {
	TokenSHA256 string
	Tags        []string
	Identity    string
}

// Send tells a source host what to send and where.
type Send struct {
	Spec
	URL        string
	Token      string
	CertSHA256 string
}

// Status reports a ticket or a send.
type Status struct {
	State string
	Error string `json:",omitempty"`
	Sent  int64
	Total int64
	Wire  int64
}

// TokenDigest is what a Ticket stores of a token.
func TokenDigest(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// unverified leaves the checking of an Agent's certificate, which it signed
// itself, to the caller.
func unverified() *tls.Config { //nolint:forbidigo
	return crypto.CreateTLSConfiguration(true)
}

// pinnedClient reaches a peer Agent directly, accepting only the certificate
// the Server saw on it.
func pinnedClient(certSHA256 string) *http.Client {
	config := unverified()
	config.VerifyConnection = func(state tls.ConnectionState) error {
		if len(state.PeerCertificates) == 0 || fingerprint(state.PeerCertificates[0]) != certSHA256 {
			return errors.New("the destination presented another certificate")
		}
		return nil
	}
	// The address comes from an environment an administrator added.
	transport := ssrf.NewTransport(config)
	transport.Proxy = nil
	return &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func fingerprint(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.Raw)
	return hex.EncodeToString(sum[:])
}

// Fingerprint reads the certificate of an Agent at host:port.
func Fingerprint(ctx context.Context, address string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	raw, err := ssrf.DialContext(ctx, "tcp", address)
	if err != nil {
		return "", err
	}
	conn := tls.Client(raw, unverified())
	defer logs.CloseAndLogErr(conn)
	if err := conn.HandshakeContext(ctx); err != nil {
		return "", err
	}
	state := conn.ConnectionState()
	if len(state.PeerCertificates) == 0 {
		return "", errors.New("the Agent presented no certificate")
	}
	return fingerprint(state.PeerCertificates[0]), nil
}

// Push sends a stream to a peer's receive endpoint and waits until it has
// loaded it.
func Push(ctx context.Context, address, token, certSHA256 string, body io.Reader) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", tarContent)
	req.Header.Set("Authorization", "Bearer "+token)
	client := pinnedClient(certSHA256)
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("cannot send to the destination: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var status Status
	if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&status) != nil && resp.StatusCode == http.StatusOK {
		return errors.New("the destination did not confirm the transfer")
	}
	if resp.StatusCode != http.StatusOK || status.Error != "" {
		return fmt.Errorf("the destination refused the image (%d): %s", resp.StatusCode, status.Error)
	}
	return nil
}

// Probe checks from this host that a peer Agent can be reached.
func Probe(ctx context.Context, address, certSHA256 string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(address, "/")+Route+"/ping", nil)
	if err != nil {
		return err
	}
	client := pinnedClient(certSHA256)
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("the destination does not support image sync (%d)", resp.StatusCode)
	}
	return nil
}

// ErrUnsupported marks an Agent without the image sync endpoints.
var ErrUnsupported = errors.New("the Agent does not support image sync, update the Companion Agent")

// ErrForgotten marks a transfer the Agent no longer knows.
var ErrForgotten = errors.New("the Agent no longer knows the transfer, it was probably restarted")

func (e *Engine) call(ctx context.Context, method, path string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = strings.NewReader(string(data))
	}
	resp, err := e.do(ctx, method, Route+path, nil, body, "application/json")
	if errors.Is(err, errNotFound) {
		return ErrUnsupported
	}
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if out == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
}

// CheckAgent fails when the Agent behind the engine cannot sync images.
func (e *Engine) CheckAgent(ctx context.Context) error {
	var info struct{ Version int }
	if err := e.call(ctx, http.MethodGet, "", nil, &info); err != nil {
		return err
	}
	if info.Version != Version {
		return ErrUnsupported
	}
	return nil
}

func (e *Engine) PutTicket(ctx context.Context, id string, ticket Ticket) error {
	return e.call(ctx, http.MethodPut, "/tickets/"+url.PathEscape(id), ticket, nil)
}

func (e *Engine) TicketStatus(ctx context.Context, id string) (status Status, err error) {
	err = e.call(ctx, http.MethodGet, "/tickets/"+url.PathEscape(id), nil, &status)
	return status, err
}

func (e *Engine) StartSend(ctx context.Context, id string, send Send) error {
	return e.call(ctx, http.MethodPut, "/sends/"+url.PathEscape(id), send, nil)
}

func (e *Engine) SendStatus(ctx context.Context, id string) (status Status, err error) {
	err = e.call(ctx, http.MethodGet, "/sends/"+url.PathEscape(id), nil, &status)
	return status, err
}

func (e *Engine) CancelSend(ctx context.Context, id string) error {
	return e.call(ctx, http.MethodDelete, "/sends/"+url.PathEscape(id), nil, nil)
}

// Pull has the Agent behind the engine prepare a stream and returns it with the
// size of the archive in it, or zero when that is not known.
func (e *Engine) Pull(ctx context.Context, spec Spec) (io.ReadCloser, int64, error) {
	data, err := json.Marshal(spec)
	if err != nil {
		return nil, 0, err
	}
	resp, err := e.do(ctx, http.MethodPost, Route+"/export", nil, strings.NewReader(string(data)), "application/json")
	if errors.Is(err, errNotFound) {
		return nil, 0, ErrUnsupported
	}
	if err != nil {
		return nil, 0, err
	}
	total, _ := strconv.ParseInt(resp.Header.Get(totalHeader), 10, 64)
	return resp.Body, total, nil
}

// ProbeFrom asks the Agent behind the engine whether it can reach a peer.
func (e *Engine) ProbeFrom(ctx context.Context, address, certSHA256 string) error {
	var status Status
	if err := e.call(ctx, http.MethodPost, "/probe", Send{URL: address, CertSHA256: certSHA256}, &status); err != nil {
		return err
	}
	if status.Error != "" {
		return errors.New(status.Error)
	}
	return nil
}
