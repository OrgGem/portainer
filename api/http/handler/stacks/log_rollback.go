package stacks

import (
	"context"
	"slices"
	"time"

	"github.com/portainer/portainer/api/stacks/logexport"
)

const (
	rollbackPending = "Rollback pending"
	rollingBack     = "Rolling back"
	rolledBack      = "Rolled back"
)

func rollbackNeeded(s collectorStatus) bool {
	return s.SyncState == rollbackPending || s.SyncState == rollingBack
}

// Never copy a backup from the host or store a second copy of destinations,
// expressions or credentials in the DB. Recreate the last confirmed graph
// exclusively from newly authorized routes and compare its logical digest.
func restoreCollector(ctx context.Context, target revisionTarget, s collectorStatus, save func(collectorRegistration) error, refresh func() ([]logexport.CollectorRoute, error)) collectorStatus {
	if !rollbackNeeded(s) || !s.HotReload || s.AppliedRevision == 0 || s.PendingStop || s.Paused {
		return haltAfterRollback(ctx, target, s, save, "Cannot safely roll back this operation")
	}
	generation, err := target.process(ctx)
	if err != nil || generation == "" || generation != s.StartedAt || generation != s.AttemptStart {
		return haltAfterRollback(ctx, target, s, save, "Collector changed before rollback")
	}
	fresh, err := refresh()
	if err != nil {
		return haltAfterRollback(ctx, target, s, save, "Cannot verify sources before rollback")
	}
	previous := make([]logexport.CollectorRoute, 0, len(s.ActiveRoutes))
	for _, key := range s.ActiveRoutes {
		i := slices.IndexFunc(fresh, func(r logexport.CollectorRoute) bool { return routeKey(r) == key })
		if i < 0 {
			return haltAfterRollback(ctx, target, s, save, "A previous route is no longer authorized or available")
		}
		previous = append(previous, fresh[i])
	}
	cfg, err := logexport.CollectorConfig(previous)
	if err != nil || digestOf(cfg) != s.Digest {
		return haltAfterRollback(ctx, target, s, save, "The previous approved configuration has changed")
	}
	return runRevision(ctx, target, s, cfg, previous, save, true)
}

// Do not recursively retry a failed rollback. A stopped container can only
// resume through another validated apply. Keep the intent for reconciliation.
func haltAfterRollback(ctx context.Context, target revisionTarget, s collectorStatus, save func(collectorRegistration) error, reason string) collectorStatus {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 12*time.Second)
	defer cancel()
	s.SyncState = "Failed"
	s.Failures = min(s.Failures, 4) + 1
	s.RetryAfter = time.Now().Add(collectorInterval << (s.Failures - 1)).Unix()
	s.Problem = reason
	if target.halt(cleanup) != nil {
		s.PendingStop = true
		s.Problem += ". Cannot confirm stop. Previous exports may still be active"
	} else {
		s.Running = false
		s.Problem += ". Collector stopped because rollback could not be verified"
	}
	s.LastError = s.Problem
	if save(s.collectorRegistration) != nil {
		s.Problem += ". Could not persist rollback failure"
	}
	return s
}
