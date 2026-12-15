// Command logsync runs next to Vector without network access or a Docker socket.
// Docker captures only per-file counters and sanitized errors in stdout.
package main

import (
	"encoding/json"
	"errors"
	"os"
	"time"

	"github.com/portainer/portainer/api/stacks/logsync"
)

func main() {
	var job logsync.Job
	if len(os.Args) != 3 || json.Unmarshal([]byte(os.Args[1]), &job) != nil || job.Validate() != nil {
		os.Exit(2)
	}
	output := json.NewEncoder(os.Stdout)
	run := func(dates []string) bool {
		ok := true
		report := logsync.Report{At: time.Now().UTC()}
		for _, date := range dates {
			r, err := job.Run("/archive", "/daily", date, report.At)
			if err != nil {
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
				ok = false
			}
			report.Results = append(report.Results, r)
		}
		if output.Encode(report) != nil {
			os.Exit(1)
		}
		return ok
	}
	if os.Args[2] != "schedule" {
		// An empty date performs only the storage preflight.
		if !run([]string{os.Args[2]}) {
			os.Exit(1)
		}
		return
	}
	var last, retry time.Time
	for {
		now := time.Now()
		slot := job.Slot(now)
		if !slot.Equal(last) && !now.Before(retry) {
			if run(job.Dates(now)) {
				last = slot
			} else {
				retry = time.Now().Add(5 * time.Minute)
			}
		}
		time.Sleep(time.Minute)
	}
}
