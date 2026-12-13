package stacks

import (
	"context"
	"errors"
	"fmt"
	"slices"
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
	f.ack = fmt.Appendf(f.ack, "%d %s reloaded_total %d\n", f.stored.AttemptRevision, f.stored.OperationID, f.signals)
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
	// A new replica sorts ahead of all live replicas. Keep it waiting until
	// a previously authorized replica disappears, then fill exactly one slot.
	const ruleID = "6ba7b810-9dad-41d1-80b4-00c04fd430c8"
	routes := make([]logexport.CollectorRoute, 33)
	for i := range routes {
		routes[i] = logexport.CollectorRoute{
			EnvironmentID: 1, StackID: 1, Directory: "queries",
			Meta: logexport.Event{ContainerID: fmt.Sprintf("%064x", i), Service: "db"},
			Rule: logexport.Rule{ID: ruleID, EnabledAt: 1, EnabledBy: 1, Definition: logexport.Definition{
				DestinationID: "12345678-1234-4321-8432-000000000000", Stream: "both", Parser: "text",
				Format: logexport.Format{Codec: "JSONL", Separator: ",", Fields: []logexport.Field{
					{Source: "message", Name: "msg", Type: "string", Enabled: true},
				}},
			}},
		}
	}
	f := &simulatedCollector{stored: collectorRegistration{HotReload: true, StartedAt: "original"}}
	apply := func(input []logexport.CollectorRoute, waiting int) collectorStatus {
		t.Helper()
		kept, pending := limitRoutes(slices.Clone(input), f.stored.ActiveRoutes)
		require.Len(t, kept, 32)
		require.Equal(t, waiting, pending)
		cfg, err := logexport.CollectorConfig(kept)
		require.NoError(t, err)
		s := collectorStatus{collectorRegistration: f.stored, Running: true}
		s.PendingCapacity = pending
		next := applyRevision(t.Context(), f, s, cfg, kept, f.save)
		require.Equal(t, "Synced", next.SyncState, next.Problem)
		require.Equal(t, map[string]int{ruleID: 32}, next.Readers)
		require.Equal(t, waiting, f.stored.PendingCapacity)
		return next
	}
	initial := apply(routes[1:], 0)
	full := apply(routes, 1)
	require.Equal(t, initial.Digest, full.Digest)
	require.ElementsMatch(t, initial.ActiveRoutes, full.ActiveRoutes)
	require.NotContains(t, full.ActiveRoutes, routeKey(routes[0]))
	replaced := apply(routes[:32], 0)
	require.NotEqual(t, full.Digest, replaced.Digest)
	require.Contains(t, replaced.ActiveRoutes, routeKey(routes[0]))
	require.NotContains(t, replaced.ActiveRoutes, routeKey(routes[32]))
	require.Zero(t, f.stops)
}

func TestCollectorRollback(t *testing.T) {
	cfg, err := logexport.CollectorConfig(nil)
	require.NoError(t, err)
	reg := collectorRegistration{HotReload: true, AppliedRevision: 3, DesiredRevision: 4,
		DesiredDigest: "rejected", Digest: digestOf(cfg), StartedAt: "original", AttemptStart: "original", SyncState: rollbackPending,
		OperationID: "rejected", AttemptRevision: 4, AttemptReload: true, PendingRoutes: []string{"new-source"}}
	restore := func(f *simulatedCollector, save func(collectorRegistration) error) collectorStatus {
		return restoreCollector(t.Context(), f, collectorStatus{collectorRegistration: f.stored, Running: true}, save, func() ([]logexport.CollectorRoute, error) { return nil, nil })
	}
	t.Run("preserves request and recovers interrupted rollback", func(t *testing.T) {
		f := &simulatedCollector{stored: reg}
		missed := restore(f, func(next collectorRegistration) error {
			if next.SyncState == rolledBack {
				return errors.New("interrupted")
			}
			return f.save(next)
		})
		require.NotEmpty(t, missed.Problem)
		require.Equal(t, rollingBack, f.stored.SyncState)
		require.NotEqual(t, reg.OperationID, f.stored.OperationID)
		got := restore(f, f.save)
		require.Equal(t, rolledBack, got.SyncState)
		require.Equal(t, reg.DesiredDigest, got.DesiredDigest)
		require.Equal(t, reg.AppliedRevision, got.AppliedRevision)
		require.Equal(t, reg.DesiredRevision, got.DesiredRevision)
		require.Empty(t, got.PendingRoutes)
		require.NotEmpty(t, got.Problem)
		require.Equal(t, digestOf(f.file), got.FileSHA)
		require.Equal(t, 1, f.signals)
		require.Zero(t, f.stops)
	})
	for _, test := range []string{"source removed", "content changed", "stop requested", "new process", "bad file"} {
		t.Run(test, func(t *testing.T) {
			f := &simulatedCollector{stored: reg}
			switch test {
			case "source removed":
				f.stored.ActiveRoutes = []string{"revoked"}
			case "content changed":
				f.stored.Digest = "other"
			case "stop requested":
				f.stored.PendingStop = true
			case "new process":
				f.stored.StartedAt = "previous"
			case "bad file":
				f.corrupt = true
			}
			got := restore(f, f.save)
			require.False(t, got.Running)
			require.Equal(t, "Failed", got.SyncState)
			require.Equal(t, 1, f.stops)
			require.Zero(t, f.signals)
			require.Equal(t, reg.AppliedRevision, got.AppliedRevision)
		})
	}
}

// A transport error can arrive either side of the remote change. Preserve
// the simulated host but reconstruct the controller from persisted state.
type interruptedTarget struct {
	*simulatedCollector
	point string
}

func (f *interruptedTarget) stage(ctx context.Context, data []byte, rules []logexport.Rule) error {
	if f.point == "before-rename" {
		return errors.New("write interrupted")
	}
	if err := f.simulatedCollector.stage(ctx, data, rules); err != nil {
		return err
	}
	if f.point == "after-rename" {
		return errors.New("rename response lost")
	}
	return nil
}

func (f *interruptedTarget) activate(ctx context.Context, reload bool) error {
	if f.point == "before-signal" {
		return errors.New("connection unavailable")
	}
	if err := f.simulatedCollector.activate(ctx, reload); err != nil {
		return err
	}
	if f.point == "after-signal" {
		return errors.New("signal response lost")
	}
	return nil
}

func TestCollectorInterruptedApply(t *testing.T) {
	cfg, err := logexport.CollectorConfig(nil)
	require.NoError(t, err)
	for _, point := range []string{"before-rename", "after-rename", "before-signal", "after-signal", "after-ack"} {
		t.Run(point, func(t *testing.T) {
			previous := []byte("last verified configuration")
			request := logexport.RoutingRequest{ID: "intent", Revision: 8}
			host := &simulatedCollector{file: previous, loseCommit: point == "after-ack", stored: collectorRegistration{
				Request: &request, HotReload: true, StartedAt: "original", SyncState: "Pending", DesiredRevision: 8, AppliedRevision: 7, FileSHA: digestOf(previous),
			}}
			broken := &interruptedTarget{simulatedCollector: host, point: point}
			status := func() collectorStatus { return collectorStatus{collectorRegistration: host.stored, Running: true} }
			failed := applyRevision(t.Context(), broken, status(), cfg, nil, host.save)
			require.NotEmpty(t, failed.Problem)
			require.False(t, routingConfirmed(failed, request, "start"))
			require.NotEqual(t, "Synced", host.stored.SyncState)
			require.EqualValues(t, 7, host.stored.AppliedRevision)
			require.Equal(t, digestOf(previous), host.stored.FileSHA)
			require.Equal(t, point == "before-rename", string(previous) == string(host.file))
			operation := host.stored.OperationID
			alreadySignalled := host.signals > 0
			host.loseCommit = false
			result := applyRevision(t.Context(), host, status(), cfg, nil, host.save)
			require.Empty(t, result.Problem)
			require.True(t, routingConfirmed(result, request, "start"))
			require.Equal(t, digestOf(host.file), result.FileSHA)
			require.Equal(t, 1, host.signals)
			require.Equal(t, alreadySignalled, operation == result.OperationID)
		})
	}
}
