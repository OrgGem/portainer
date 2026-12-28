package useractivity

import (
	"errors"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/audit"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/stacks/logexport"
)

// CheckAuditCollector requires a confirmed configuration revision for
// environment-bound profiles. Never edit an application graph or restart a
// collector to expose an audit port. The isolated mTLS endpoint is provisioned
// by the operator and checked separately. This runs only on client renewal.
func CheckAuditCollector(store dataservices.DataStore) func(audit.Destination) error {
	return func(d audit.Destination) error {
		var r logexport.CollectorRegistration
		if d.EnvironmentID <= 0 || store == nil ||
			store.Connection().GetObject(logexport.Bucket, portainer.LogCollectorKey(portainer.EndpointID(d.EnvironmentID)), &r) != nil ||
			!auditCollectorReady(d.Mode, &r, time.Now().Unix()) {
			return errors.New("audit collector is not verified")
		}
		return nil
	}
}

func auditCollectorReady(mode string, r *logexport.CollectorRegistration, now int64) bool {
	if mode != "managed" && mode != "external" || (mode == "external") != (r.External != nil) {
		return false
	}
	return r.SyncState == "Synced" && r.AppliedRevision != 0 && r.AppliedRevision == r.DesiredRevision &&
		r.HostID != "" && r.ContainerID != "" && r.FileSHA != "" && r.HotReload &&
		!r.Paused && !r.PendingStop && !r.QuotaSuspended && r.ImageChange == nil &&
		max(r.Applied, r.LastVerified) >= now-600
}
