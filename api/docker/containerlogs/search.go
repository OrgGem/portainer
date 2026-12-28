package containerlogs

import (
	"bytes"
	"context"
	"errors"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/portainer/portainer/api/logs"
)

const (
	// MaxLimit is the largest number of results one search returns.
	MaxLimit = 5000
	// MaxContext is the largest number of lines returned around each match.
	MaxContext = 20
	// maxResultBytes bounds the text returned by one search.
	maxResultBytes = 8 << 20
)

// ErrNothingScanned reports that the time budget ran out before the first line arrived.
var ErrNothingScanned = errors.New("the search timed out before reading any line, narrow the time range")

// Query selects the log lines to return. The time range is applied by Docker,
// then the keyword, then the limit on the number of results.
type Query struct {
	Since, Until time.Time
	// Keyword is matched without regard to case against the text without color
	// codes. A leading "!" selects the lines that do not contain it.
	Keyword string
	// Limit is the number of matching lines to return, between 1 and MaxLimit.
	Limit int
	// Context is the number of lines to return before and after each match.
	Context int
	// OldestFirst returns the first matches of the range and stops reading once
	// it has them. The default returns the last matches.
	OldestFirst bool
}

// Result is the outcome of a search, with its lines in the order Docker sent them.
type Result struct {
	Lines []Line `json:"lines" validate:"required"`
	// Number of matching lines counted against the limit
	Matches int `json:"matches" validate:"required"`
	// Number of matching lines found, including those beyond the limit
	Found int `json:"found" validate:"required"`
	// Number of lines read
	Scanned int `json:"scanned" validate:"required"`
	// More matches exist than were returned
	More bool `json:"more" validate:"required"`
	// Reading stopped before the end of the time range
	Partial bool `json:"partial" validate:"required"`
	// Where to resume a partial or oldest first search from, exclusive
	Next string `json:"next,omitempty"`
	// Timestamp of the oldest line Docker still keeps
	Oldest string `json:"oldest,omitempty"`
}

// Source is the part of the Docker client that a search needs.
type Source interface {
	ContainerLogs(ctx context.Context, containerID string, options container.LogsOptions) (io.ReadCloser, error)
}

var ansiEscape = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

type kept struct {
	line Line
	seq  int
}

type collector struct {
	query   Query
	keyword []byte
	exclude bool

	lines   []kept
	matches []int // sequence numbers of the counted matches
	before  []kept
	after   int
	seq     int
	size    int
	found   int
	more    bool

	lastSeen  time.Time
	lastMatch time.Time
}

func newCollector(query Query) *collector {
	keyword := query.Keyword
	exclude := len(keyword) > 1 && strings.HasPrefix(keyword, "!")
	if exclude {
		keyword = keyword[1:]
	}

	return &collector{query: query, keyword: bytes.ToLower([]byte(keyword)), exclude: exclude}
}

func (c *collector) matching(text string) bool {
	if len(c.keyword) == 0 {
		return true
	}

	raw := []byte(text)
	if bytes.IndexByte(raw, 0x1b) >= 0 {
		raw = ansiEscape.ReplaceAll(raw, nil)
	}

	return bytes.Contains(bytes.ToLower(raw), c.keyword) != c.exclude
}

// add collects one line and reports whether reading must continue.
func (c *collector) add(line Line) bool {
	c.seq++
	if line.at.After(c.lastSeen) {
		c.lastSeen = line.at
	}

	entry := kept{line: line, seq: c.seq}
	matched := c.matching(line.Text)
	entry.line.Match = matched && len(c.keyword) > 0
	if matched {
		c.found++
	}

	full := c.query.OldestFirst && len(c.matches) == c.query.Limit

	switch {
	case matched && !full:
		for _, previous := range c.before {
			c.push(previous)
		}
		c.before = c.before[:0]
		c.push(entry)
		c.matches = append(c.matches, entry.seq)
		c.lastMatch = line.at
		c.after = c.query.Context
		c.trim()
	case c.after > 0:
		c.more = c.more || (full && matched)
		c.push(entry)
		c.after--
	default:
		c.more = c.more || (full && matched)
		if c.query.Context > 0 {
			if len(c.before) == c.query.Context {
				c.before = c.before[1:]
			}
			c.before = append(c.before, entry)
		}
	}

	if !c.query.OldestFirst {
		return true
	}

	if c.size > maxResultBytes {
		c.more = true

		return false
	}

	if len(c.matches) == c.query.Limit && c.after == 0 {
		c.more = true

		return false
	}

	return true
}

func (c *collector) push(entry kept) {
	c.lines = append(c.lines, entry)
	c.size += len(entry.line.Text)
}

// trim drops the oldest matches, with their context, when the newest matches are wanted.
func (c *collector) trim() {
	if c.query.OldestFirst {
		return
	}

	for len(c.matches) > 1 && (len(c.matches) > c.query.Limit || c.size > maxResultBytes) {
		c.matches = c.matches[1:]
		c.more = true

		first := c.matches[0] - c.query.Context
		for len(c.lines) > 0 && c.lines[0].seq < first {
			c.size -= len(c.lines[0].line.Text)
			c.lines = c.lines[1:]
		}
	}
}

func (c *collector) result() Result {
	res := Result{
		Lines:   make([]Line, len(c.lines)),
		Matches: len(c.matches),
		Found:   c.found,
		Scanned: c.seq,
		More:    c.more,
	}

	for i, entry := range c.lines {
		res.Lines[i] = entry.line
		res.Lines[i].Gap = i > 0 && entry.seq != c.lines[i-1].seq+1
	}

	return res
}

func (q Query) options() container.LogsOptions {
	options := container.LogsOptions{ShowStdout: true, ShowStderr: true, Timestamps: true}
	if !q.Since.IsZero() {
		options.Since = q.Since.UTC().Format(time.RFC3339Nano)
	}
	if !q.Until.IsZero() {
		options.Until = q.Until.UTC().Format(time.RFC3339Nano)
	}
	// Docker applies tail before the time filters, so it can only be used to
	// find the last lines when no end time or keyword narrows the range.
	if q.Keyword == "" && q.Until.IsZero() && !q.OldestFirst {
		options.Tail = strconv.Itoa(q.Limit)
	}

	return options
}

// Scans reports whether the query reads more lines than it returns.
func (q Query) Scans() bool {
	return q.options().Tail == ""
}

// Search reads the log of a container and returns the lines selected by query.
// It stops reading after budget and then returns a partial result.
func Search(ctx context.Context, source Source, containerID string, tty bool, query Query, budget time.Duration) (Result, error) {
	scanCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()

	collected := newCollector(query)

	err := read(scanCtx, source, containerID, tty, query.options(), collected.add)
	partial := false
	if err != nil {
		if ctx.Err() != nil || !errors.Is(scanCtx.Err(), context.DeadlineExceeded) {
			return Result{}, err
		}
		if collected.seq == 0 {
			return Result{}, ErrNothingScanned
		}
		partial = true
	}

	res := collected.result()
	res.Partial = partial

	switch {
	case partial && (!query.OldestFirst || len(collected.matches) < query.Limit):
		res.Next = after(collected.lastSeen)
	case query.OldestFirst && res.More:
		res.Next = after(collected.lastMatch)
	}

	return res, nil
}

// after returns the first instant following at, as Docker includes its bounds.
func after(at time.Time) string {
	if at.IsZero() {
		return ""
	}

	return at.Add(time.Nanosecond).UTC().Format(time.RFC3339Nano)
}

// Oldest returns the timestamp of the first line Docker still keeps for a container.
func Oldest(ctx context.Context, source Source, containerID string, tty bool) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	oldest := ""
	err := read(ctx, source, containerID, tty, container.LogsOptions{ShowStdout: true, ShowStderr: true, Timestamps: true}, func(line Line) bool {
		oldest = line.Time

		return false
	})

	return oldest, err
}

func read(ctx context.Context, source Source, containerID string, tty bool, options container.LogsOptions, emit func(Line) bool) error {
	// Canceling tells Docker to stop sending when reading ends early.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	stream, err := source.ContainerLogs(ctx, containerID, options)
	if err != nil {
		return err
	}
	defer logs.CloseAndLogErr(stream)

	return Read(stream, tty, emit)
}
