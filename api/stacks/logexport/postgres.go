package logexport

import (
	"regexp"
	"strings"
	"time"
)

var (
	pgCompleted = regexp.MustCompile(`(?s)^duration:\s+[0-9.]+ ms\s+(?:statement|execute [^:\n]+):\s+(.+)$`)
	pgVerb      = regexp.MustCompile(`^\s*([a-zA-Z]+)\b`)
)

// The PostgreSQL jsonlog parser exposes the original fields plus four derived
// fields. Only statement completions and errors have a meaningful outcome.
// In particular a log_statement entry alone is not evidence of success.
func postgresStatement(row map[string]any) bool {
	stamp, _ := row["timestamp"].(string)
	ts, err := time.Parse("2006-01-02 15:04:05 UTC", stamp)
	if err != nil {
		return false
	}
	var sql, status string
	switch row["error_severity"] {
	case "LOG":
		if code, ok := row["state_code"]; ok && code != "00000" {
			return false
		}
		msg, _ := row["message"].(string)
		parts := pgCompleted.FindStringSubmatch(msg)
		if parts == nil {
			return false
		}
		sql, status = parts[1], "success"
	case "ERROR":
		sql, _ = row["statement"].(string)
		status = "error"
	default:
		return false
	}
	if strings.TrimSpace(sql) == "" {
		return false
	}
	action, _ := row["ps"].(string)
	if action == "" || action == "idle" {
		if parts := pgVerb.FindStringSubmatch(sql); parts != nil {
			action = strings.ToUpper(parts[1])
		}
	}
	row["datetime"] = ts.UTC().Format("2006-01-02T15:04:05.000Z")
	row["event_action"] = action
	row["query_string"] = sql
	row["status"] = status
	return true
}
