// Command logsync runs next to Vector without network access or a Docker socket.
// Docker captures only per-file counters and sanitized errors in stdout.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/portainer/portainer/api/stacks/logsync"
)

func main() {
	var job logsync.Job
	if len(os.Args) != 3 || json.Unmarshal([]byte(os.Args[1]), &job) != nil || job.Validate() != nil {
		os.Exit(2)
	}
	output := json.NewEncoder(os.Stdout)
	scheduled := os.Args[2] == "schedule"
	run := func(dates []string) bool {
		ok := true
		now := time.Now().UTC()
		today := now.In(job.Location()).Format(time.DateOnly)
		report := logsync.Report{At: now}
		for _, date := range dates {
			r, err := job.Run("/archive", "/daily", date, report.At)
			if err != nil {
				if scheduled && date != today && errors.Is(err, logsync.ErrArchiveExpired) {
					r.Status = "Preserved"
					r.Problem = "Archive expired; existing daily file kept"
				} else if scheduled && date != today && errors.Is(err, logsync.ErrRuleVersion) {
					r.Status = "Preserved"
					r.Problem = "Existing daily file belongs to a previous rule version"
				} else {
					r.Status = "Failed"
					var pe *os.PathError
					switch {
					case errors.Is(err, os.ErrPermission):
						r.Problem = "Check archive read access and output directory ownership"
					case errors.As(err, &pe):
						r.Problem = "Storage operation failed: " + pe.Err.Error()
					default:
						r.Problem = err.Error()
					}
					// Deterministic version conflicts cannot self-heal on 5-minute retries.
					if !scheduled || !errors.Is(err, logsync.ErrRuleVersion) {
						ok = false
					}
				}
			}
			report.Results = append(report.Results, r)
		}
		if output.Encode(report) != nil {
			os.Exit(1)
		}
		return ok
	}
	if !scheduled {
		// An empty date performs only the storage preflight.
		if !run([]string{os.Args[2]}) {
			os.Exit(1)
		}
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	var last, retry time.Time
	for {
		if ctx.Err() != nil {
			return
		}
		now := time.Now()
		slot := job.Slot(now)
		if !slot.Equal(last) && !now.Before(retry) {
			if run(job.Dates(now)) {
				last = slot
			} else {
				retry = time.Now().Add(5 * time.Minute)
			}
		}
		timer := time.NewTimer(time.Minute)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}
