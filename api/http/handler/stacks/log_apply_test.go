package stacks

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"testing"

	"github.com/portainer/portainer/api/stacks/logexport"
	"github.com/stretchr/testify/require"
)

type simulatedCollector struct {
	stored                       collectorRegistration
	file, ack                    []byte
	signals, stops               int
	corrupt, loseCommit, restart bool
}

func (f *simulatedCollector) save(next collectorRegistration) error {
	if f.loseCommit && (next.SyncState == "Synced" || next.SyncState == "Failed") {
		return errors.New("database unavailable")
	}
	f.stored = next
	return nil
}
func (f *simulatedCollector) stage(_ context.Context, data []byte, _ []logexport.Rule) error {
	f.file = data
	return nil
}
func (f *simulatedCollector) read(_ context.Context, path string) ([]byte, error) {
	if path == logexport.AckFile {
		return f.ack, nil
	}
	if f.corrupt {
		return []byte("different"), nil
	}
	return f.file, nil
}
func (f *simulatedCollector) process(context.Context) (string, error) {
	if f.restart && f.signals > 0 {
		return "restarted", nil
	}
	return "original", nil
}
func (f *simulatedCollector) activate(_ context.Context, reload bool) error {
	if !reload {
		return errors.New("unexpected restart")
	}
	f.signals++
	f.ack = fmt.Appendf(f.ack, "%d %s reloaded_total %d\n", f.stored.DesiredRevision, f.stored.OperationID, f.signals)
	return nil
}
func (f *simulatedCollector) halt(context.Context) error { f.stops++; return nil }

func TestCollectorRecovery(t *testing.T) {
	a, err := logexport.CollectorConfig(nil)
	require.NoError(t, err)
	b := []byte(`{"sources":{},"transforms":{},"sinks":{}}`)
	for _, stop := range []bool{false, true} {
		t.Run(fmt.Sprintf("revoke=%t", stop), func(t *testing.T) {
			f := &simulatedCollector{loseCommit: true, stored: collectorRegistration{
				HotReload: true, StartedAt: "original", DesiredRevision: 2, AppliedRevision: 1, SyncState: "Pending", Digest: digestOf(a),
			}}
			apply := func(cfg []byte) collectorStatus {
				return applyRevision(t.Context(), f, collectorStatus{collectorRegistration: f.stored, Running: true}, cfg, nil, f.save)
			}
			failed := apply(b)
			require.NotEmpty(t, failed.Problem)
			require.Equal(t, "Verifying", f.stored.SyncState)
			require.EqualValues(t, 1, f.stored.AppliedRevision)
			op := f.stored.OperationID
			f.loseCommit = false
			if stop {
				f.stored.DesiredRevision++
				f.stored.PendingStop = true
				f.stored.SyncState = "Pending"
				got := apply(a)
				require.Equal(t, "Synced", got.SyncState)
				require.EqualValues(t, 3, got.AppliedRevision)
				require.NotEqual(t, op, got.OperationID)
				require.EqualValues(t, 1, got.Baseline)
				require.Equal(t, 2, f.signals)
				require.False(t, got.PendingStop)
			} else {
				got := apply(b)
				require.Equal(t, "Synced", got.SyncState)
				require.EqualValues(t, 2, got.AppliedRevision)
				require.Equal(t, op, got.OperationID)
				require.Equal(t, 1, f.signals)
			}
		})
	}
}

func TestCollectorFailClosed(t *testing.T) {
	cfg, err := logexport.CollectorConfig(nil)
	require.NoError(t, err)
	for _, corrupt := range []bool{true, false} {
		f := &simulatedCollector{corrupt: corrupt, restart: !corrupt}
		got := applyRevision(t.Context(), f, collectorStatus{Running: true, collectorRegistration: collectorRegistration{HotReload: true, PendingStop: true}}, cfg, nil, f.save)
		require.Equal(t, "Failed", got.SyncState)
		require.Zero(t, got.AppliedRevision)
		require.True(t, got.PendingStop)
		require.Equal(t, 1, f.stops)
		if corrupt {
			require.Zero(t, f.signals)
		} else {
			require.Equal(t, 1, f.signals)
		}
	}
}

func TestCollectorCapacityKeepsActiveRoutes(t *testing.T) {
	routes := make([]logexport.CollectorRoute, 33)
	for i := range routes {
		routes[i].Rule.ID = strconv.Itoa(i)
	}
	active := routeKey(routes[32])
	kept, pending := limitRoutes(routes, []string{active})
	require.Len(t, kept, 32)
	require.Equal(t, 1, pending)
	require.Equal(t, active, routeKey(kept[0]))
}
