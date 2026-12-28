package useractivity

import (
	"testing"

	"github.com/portainer/portainer/api/stacks/logexport"
	"github.com/stretchr/testify/require"
)

func TestAuditCollectorReadyRequiresMatchingAcknowledgedRevision(t *testing.T) {
	const now = 10_000
	good := logexport.CollectorRegistration{
		HostID: "host", ContainerID: "id", HotReload: true, DesiredRevision: 5,
		AppliedRevision: 5, SyncState: "Synced", LastVerified: now, FileSHA: "verified",
	}
	require.True(t, auditCollectorReady("managed", &good, now))
	require.False(t, auditCollectorReady("external", &good, now))
	external := good
	external.External = &logexport.ExternalCollector{}
	require.True(t, auditCollectorReady("external", &external, now))
	require.False(t, auditCollectorReady("managed", &external, now))
	for _, change := range []func(*logexport.CollectorRegistration){
		func(r *logexport.CollectorRegistration) { r.Paused = true },
		func(r *logexport.CollectorRegistration) { r.PendingStop = true },
		func(r *logexport.CollectorRegistration) { r.LastVerified = now - 601 },
		func(r *logexport.CollectorRegistration) { r.SyncState = "Pending" },
		func(r *logexport.CollectorRegistration) { r.DesiredRevision++ },
		func(r *logexport.CollectorRegistration) { r.FileSHA = "" },
		func(r *logexport.CollectorRegistration) { r.ImageChange = &logexport.ImageChange{} },
	} {
		r := good
		change(&r)
		require.False(t, auditCollectorReady("managed", &r, now))
	}
}
