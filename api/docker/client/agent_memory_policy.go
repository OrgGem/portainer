package client

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/pkg/agentsign"
	"github.com/portainer/portainer/pkg/fips"
	"github.com/portainer/portainer/pkg/memorypriority"
	"github.com/portainer/portainer/pkg/memorypriority/wire"
)

// SyncMemoryPriority requires an Agent with per-request signature verification.
// The daemon and nonce must match this exact round trip, even on a retry.
func (f *ClientFactory) SyncMemoryPriority(ctx context.Context, ep *portainer.Endpoint, daemon string, revision int64, policy memorypriority.Policy) error {
	if f.signatureService == nil || fips.FIPSMode() {
		return errors.New("memory protection requires signed Agent requests")
	}
	var nonce [wire.NonceBytes]byte
	rand.Read(nonce[:])
	update := wire.Update{Version: wire.Version, DaemonID: daemon, Revision: revision, Nonce: hex.EncodeToString(nonce[:]), Policy: policy}
	if err := update.Validate(); err != nil {
		return err
	}
	body, err := json.Marshal(update)
	if err != nil || len(body) > wire.MaxBody {
		return errors.New("cannot encode memory protection policy")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, cli, err := f.agentHostRequest(ctx, ep, http.MethodPut, wire.Path, "", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer cli.CloseIdleConnections()
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Cache-Control", "no-store")
	// A generic proxied Docker request carries the standard identity, but
	// cannot obtain this additional signature over the body and exact route.
	if err := f.signatureService.SignRequest(req, body, agentsign.ReasonPortainer); err != nil {
		return err
	}
	resp, err := cli.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound, http.StatusMethodNotAllowed:
		return errors.New("Agent does not support memory protection. Update the Companion Agent")
	case http.StatusConflict:
		return errors.New("Agent memory policy conflicts with the daemon or revision")
	default:
		return errors.New("Agent did not accept the memory protection policy")
	}
	const maxAck = 4096
	payload, err := io.ReadAll(io.LimitReader(resp.Body, maxAck+1))
	var got wire.Receipt
	want, digestErr := update.Receipt()
	if err != nil || len(payload) > maxAck || json.Unmarshal(payload, &got) != nil || digestErr != nil || got != want {
		return errors.New("Agent did not confirm the current memory protection policy")
	}
	return ctx.Err()
}
