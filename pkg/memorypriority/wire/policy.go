// Package wire defines the authenticated Portainer-to-Agent memory policy protocol.
// A receipt proves agreement, not authorization to stop a container.
package wire

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/portainer/portainer/pkg/memorypriority"
)

const (
	Path       = "/host/memory-priority"
	Version    = 1
	MaxBody    = 128 << 10
	NonceBytes = 16
)

// Update is sent in full on every sync. A restarted Agent never needs to
// reconstruct an active policy from an earlier ACK or a partial update.
type Update struct {
	Version  int                   `json:"version"`
	DaemonID string                `json:"daemonId"`
	Revision int64                 `json:"revision"`
	Nonce    string                `json:"nonce"`
	Policy   memorypriority.Policy `json:"policy"`
}

func (u Update) Validate() error {
	nonce, err := hex.DecodeString(u.Nonce)
	if u.Version != Version || u.Revision < 1 || u.DaemonID == "" || len(u.DaemonID) > 256 || err != nil || len(nonce) != NonceBytes {
		return errors.New("invalid memory protection sync request")
	}
	// A tombstone retains the revision that revoked the previous rules.
	if u.Policy.Mode == "disabled" {
		if len(u.Policy.KeepOrder) != 0 || u.Policy.ThresholdsMiB != (memorypriority.Thresholds{}) || u.Policy.RecoveryStableSeconds != 0 {
			return errors.New("revocation must not contain memory protection rules")
		}
		return nil
	}
	return u.Policy.Validate()
}

type Receipt struct {
	Version  int    `json:"version"`
	DaemonID string `json:"daemonId"`
	Revision int64  `json:"revision"`
	Nonce    string `json:"nonce"`
	Digest   string `json:"policyDigest"`
}

// Hash the effective ordered policy after decoding. Unknown fields or a
// different order must not silently count as a successful sync.
func (u Update) Receipt() (Receipt, error) {
	buf, err := json.Marshal(u.Policy)
	if err != nil {
		return Receipt{}, err
	}
	sum := sha256.Sum256(buf)
	return Receipt{
		Version: u.Version, DaemonID: u.DaemonID, Revision: u.Revision,
		Nonce: u.Nonce, Digest: hex.EncodeToString(sum[:]),
	}, nil
}
