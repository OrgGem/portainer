// Package logsync projects existing, filtered Host archives into dated files.
package logsync

import (
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type Trim struct {
	Mode       string
	Characters string
}

func (t Trim) valid() bool {
	switch t.Mode {
	case "none", "space", "whitespace":
		return t.Characters == ""
	case "custom":
		return len(t.Characters) > 0 && len(t.Characters) <= 256 && utf8.ValidString(t.Characters) && !strings.ContainsAny(t.Characters, "\x00\r\n")
	}
	return false
}

func (t Trim) matches(r rune) bool {
	switch t.Mode {
	case "space":
		return r == ' '
	case "whitespace":
		return unicode.IsSpace(r)
	case "custom":
		return strings.ContainsRune(t.Characters, r)
	}
	return false
}

type Settings struct {
	Pattern      string
	Timezone     string
	At           string
	EveryMinutes int
	Left, Right  Trim
}

type Job struct {
	Settings
	// Archive and directory are derived from the verified collector and rule, never supplied by a browser.
	Archive, Directory, Codec, Separator string
}

var filename = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,159}$`)
var token = regexp.MustCompile(`\{[^{}]*\}`)

func (s Settings) Location() *time.Location {
	if s.Timezone == "Asia/Ho_Chi_Minh" {
		return time.FixedZone(s.Timezone, 7*60*60)
	}
	return time.UTC
}

// ErrArchiveExpired indicates that archive segments previously used to publish
// a daily file have expired or shrank; the published daily file is preserved.
var ErrArchiveExpired = errors.New("archive segments expired or shrank, previous daily file preserved")

// ErrRuleVersion indicates that an existing daily file was published by a
// different version of the same export rule.
var ErrRuleVersion = errors.New("daily file already belongs to another version of this rule; choose a new directory or filename pattern")

func (s Settings) Validate(codec string) error {
	if !s.Left.valid() || !s.Right.valid() {
		return errors.New("choose trim modes and provide literal characters for custom trim")
	}
	if s.Timezone != "Asia/Ho_Chi_Minh" && s.Timezone != "UTC" {
		return errors.New("unsupported timezone")
	}
	switch s.EveryMinutes {
	case 0, 15, 60, 360:
	default:
		return errors.New("invalid sync interval")
	}
	if s.EveryMinutes == 0 || s.At != "" {
		if t, e := time.Parse("15:04", s.At); e != nil || s.At != t.Format("15:04") {
			return errors.New("use HH:MM for the daily schedule")
		}
	}
	switch codec {
	case "JSONL", "CSV", "TSV", "LOG":
	default:
		return errors.New("invalid Host archive codec")
	}
	if len(s.Pattern) > 200 {
		return errors.New("filename pattern too long")
	}
	tokens := strings.ToUpper(s.Pattern)
	if !strings.Contains(tokens, "{YYYYMMDD}") && !(strings.Contains(tokens, "{YYYY}") && strings.Contains(tokens, "{MM}") && strings.Contains(tokens, "{DD}")) {
		return errors.New("include {YYYYMMDD} or all three of {YYYY}, {MM} and {DD}")
	}
	example := s.Filename(time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC), codec)
	if !filename.MatchString(example) || strings.Contains(example, "..") || strings.HasSuffix(example, ".") {
		return errors.New("use a flat filename with letters, digits, dots, underscores, hyphens and supported tokens")
	}
	for _, kind := range []string{"CSV", "TSV", "JSONL"} {
		if strings.HasSuffix(strings.ToUpper(example), "."+kind) && kind != codec {
			return errors.New("filename extensions do not convert the source codec")
		}
	}
	return nil
}

func (j Job) Validate() error {
	if !fs.ValidPath(j.Directory) || j.Directory == "." || j.Archive == "" {
		return errors.New("invalid archive source")
	}
	if j.Codec == "CSV" && j.Separator != "," && j.Separator != ";" && j.Separator != "|" {
		return errors.New("invalid CSV separator")
	}
	return j.Settings.Validate(j.Codec)
}

func (s Settings) Filename(day time.Time, codec string) string {
	return token.ReplaceAllStringFunc(s.Pattern, func(k string) string {
		switch strings.ToUpper(k) {
		case "{YYYYMMDD}":
			return day.Format("20060102")
		case "{YYYY}":
			return day.Format("2006")
		case "{MM}":
			return day.Format("01")
		case "{DD}":
			return day.Format("02")
		case "{EXT}":
			return strings.ToLower(codec)
		}
		return k
	})
}

func (s Settings) Line(line string) string {
	return strings.TrimRightFunc(strings.TrimLeftFunc(line, s.Left.matches), s.Right.matches)
}

func (s Settings) Day(date string, now time.Time) (time.Time, error) {
	day, err := time.ParseInLocation(time.DateOnly, date, s.Location())
	if err != nil || day.Year() < 1970 || day.After(now) {
		return time.Time{}, fmt.Errorf("choose a date between 1970 and today in %s", s.Timezone)
	}
	return day, nil
}

// Slot identifies the latest scheduled boundary in the selected timezone.
// Daily schedules publish completed days. Shorter intervals also update today.
func (s Settings) Slot(now time.Time) time.Time {
	now = now.In(s.Location())
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	if s.EveryMinutes != 0 {
		step := time.Duration(s.EveryMinutes) * time.Minute
		return start.Add(now.Sub(start).Truncate(step))
	}
	at, _ := time.Parse("15:04", s.At)
	run := start.Add(time.Duration(at.Hour()*60+at.Minute()) * time.Minute)
	if now.Before(run) {
		run = run.AddDate(0, 0, -1)
	}
	return run
}

func (s Settings) Dates(now time.Time) []string {
	slot := s.Slot(now)
	dates := []string{slot.AddDate(0, 0, -1).Format(time.DateOnly), slot.AddDate(0, 0, -2).Format(time.DateOnly)}
	if s.EveryMinutes != 0 {
		dates = append([]string{slot.Format(time.DateOnly)}, dates...)
	}
	return dates
}

type Result struct {
	Date, Filename, Status, Problem string
	Rows, Bytes                     int64
}

type Schedule struct {
	Settings                  Settings
	Output, Service, WorkerID string
	RuleVersion               int
}
type Report struct {
	At      time.Time
	Results []Result
}
