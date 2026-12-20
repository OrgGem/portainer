package logexport

import (
	"bufio"
	"bytes"
	"cmp"
	"container/heap"
	"context"
	"encoding/csv"
	"errors"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/segmentio/encoding/json"
)

const (
	archiveRecordMax = 4 << 20 // same as the daily archive reader
	archiveLineMax   = 16 << 10
	archivePageMax   = 2 << 20
)

type ArchiveFilter struct {
	From, Until                                time.Time
	ContainerID, ContainerName, Stream, Search string
	Limit                                      int
}

type ArchiveEntry struct {
	Timestamp                                time.Time
	ContainerID, ContainerName, Stream, Line string
	Message                                  string `json:",omitempty"`
}

type ArchivePage struct {
	Entries                   []ArchiveEntry
	Matched, Skipped, Scanned int
	Truncated                 bool
}

type ArchiveFields struct {
	Time, ContainerID, ContainerName, Stream bool
}

type archiveColumn struct {
	name  string
	index int
}

// Only the saved source determines which columns identify Docker events.
// A user field called "timestamp" may actually contain the application time.
func archiveColumns(rule Rule) (map[string]archiveColumn, int) {
	// Raw lines have no structured metadata, even if a line looks like JSON.
	if rule.Definition.Format.Codec == "LOG" {
		return nil, 0
	}
	cols := make(map[string]archiveColumn)
	n := 0
	for _, f := range rule.Definition.Format.Fields {
		if !f.Enabled {
			continue
		}
		if f.Type == "string" || f.Source == "timestamp" && f.Type == "timestamp" {
			switch f.Source {
			case "timestamp", "container_id", "container_name", "stream", "message":
				cols[f.Source] = archiveColumn{f.Name, n}
			}
		}
		n++
	}
	return cols, n
}

func standaloneArchiveID(rule Rule) string {
	if id, ok := strings.CutPrefix(rule.SourceID, "container/"); ok && containerDirectory.MatchString("container-"+id) {
		return id
	}
	return ""
}

func SearchableFields(rule Rule) ArchiveFields {
	cols, _ := archiveColumns(rule)
	return ArchiveFields{
		Time:          cols["timestamp"].name != "",
		ContainerID:   standaloneArchiveID(rule) != "" || cols["container_id"].name != "",
		ContainerName: cols["container_name"].name != "",
		Stream:        cols["stream"].name != "",
	}
}

type ArchiveSearch struct {
	filter     ArchiveFilter
	standalone string
	cols       map[string]archiveColumn
	width      int
	separator  byte // zero for line-oriented LOG and JSONL
	plain      bool
	stats      ArchivePage
	newest     archiveHeap
}

func NewArchiveSearch(rule Rule, filter ArchiveFilter) (*ArchiveSearch, error) {
	format := rule.Definition.Format
	if err := format.Validate(); err != nil {
		return nil, err
	}
	fields := SearchableFields(rule)
	if filter.Limit < 1 || filter.Limit > 1000 || !filter.From.Before(filter.Until) ||
		filter.ContainerID != "" && (!fields.ContainerID || !containerDirectory.MatchString("container-"+filter.ContainerID)) ||
		filter.ContainerName != "" && !fields.ContainerName ||
		filter.Stream != "" && (!fields.Stream || filter.Stream != "stdout" && filter.Stream != "stderr" && filter.Stream != "tty") {
		return nil, ErrInvalid
	}
	filter.Search = strings.ToLower(filter.Search)
	cols, width := archiveColumns(rule)
	s := &ArchiveSearch{filter: filter, standalone: standaloneArchiveID(rule), cols: cols, width: width}
	switch format.Codec {
	case "LOG":
		s.plain = true
	case "CSV":
		s.separator = format.Separator[0]
	case "TSV":
		s.separator = '\t'
	}
	return s, nil
}

// Scan accepts one hourly partition or replay file. The caller limits total
// bytes and files. Never join an incomplete active tail to the next file.
func (s *ArchiveSearch) Scan(ctx context.Context, hour time.Time, src io.Reader) error {
	hour = hour.UTC().Truncate(time.Hour)
	if !hour.Before(s.filter.Until) || !hour.Add(time.Hour).After(s.filter.From) {
		return nil
	}
	reader := bufio.NewReaderSize(src, 64<<10)
	var record []byte
	var oversized, quoted bool
	width, canQuote := 1, true
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		chunk, err := reader.ReadSlice('\n')
		if errors.Is(err, io.EOF) {
			if len(chunk) > 0 || len(record) > 0 || oversized {
				s.stats.Scanned++
				s.stats.Skipped++
				s.stats.Truncated = true
			}
			return nil
		}
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			return err
		}
		if s.separator != 0 {
			// Escaped quotes occur in pairs. A quoted field may span many
			// physical lines. Check width before csv.Reader allocates cells.
			for _, b := range chunk {
				switch {
				case b == '"' && (quoted || canQuote):
					quoted = !quoted
					canQuote = !quoted
				case !quoted:
					// A bare quote inside an unquoted cell is malformed.
					// Let csv.Reader reject it without swallowing later rows.
					canQuote = b == s.separator
					if canQuote {
						width++
					}
				}
			}
		}
		oversized = oversized || len(record)+len(chunk) > archiveRecordMax
		if !oversized {
			record = append(record, chunk...)
		}
		if err != nil || quoted {
			continue
		}
		s.stats.Scanned++
		if oversized || s.separator != 0 && width != s.width {
			s.stats.Skipped++
			s.stats.Truncated = s.stats.Truncated || oversized
		} else {
			line := bytes.TrimSuffix(record[:len(record)-1], []byte{'\r'})
			if !utf8.Valid(line) || !s.consume(hour, line) {
				s.stats.Skipped++
			}
		}
		oversized, width, canQuote, record = false, 1, true, record[:0]
	}
}

func (s *ArchiveSearch) decode(line []byte) (map[string]string, bool) {
	if s.plain {
		return nil, true
	}
	out := make(map[string]string, len(s.cols))
	if s.separator != 0 {
		r := csv.NewReader(bytes.NewReader(line))
		r.Comma = rune(s.separator)
		r.FieldsPerRecord = s.width
		cells, err := r.Read()
		if err != nil {
			return nil, false
		}
		for source, col := range s.cols {
			out[source] = cells[col.index]
		}
		return out, true
	}
	// The archive writer projects a flat object with at most 64 fields.
	// Bound allocations even if the archive contains a malformed wide object.
	t := json.NewTokenizer(line)
	if !t.Next() || t.Delim != '{' {
		return nil, false
	}
	values := make(map[string]json.RawValue, s.width)
	var key string
	for t.Next() {
		switch {
		case t.Delim == '{' || t.Delim == '[':
			return nil, false
		case t.IsKey:
			if !t.Value.String() || len(values) >= 64 {
				return nil, false
			}
			key = string(t.String())
			if _, dup := values[key]; dup {
				return nil, false
			}
		case t.Delim == 0:
			values[key] = t.Value
		}
	}
	if t.Err != nil || !json.Valid(line) {
		return nil, false
	}
	for source, col := range s.cols {
		var v string
		if json.Unmarshal(values[col.name], &v) != nil {
			return nil, false
		}
		out[source] = v
	}
	return out, true
}

// consume returns false for malformed records, true for both matches and
// well-formed events outside the requested range.
func (s *ArchiveSearch) consume(hour time.Time, line []byte) bool {
	values, ok := s.decode(line)
	if !ok {
		return false
	}
	f := s.filter
	ts := hour
	if stamp, hasTime := values["timestamp"]; hasTime {
		t, err := time.Parse(time.RFC3339Nano, stamp)
		if err != nil {
			return false
		}
		ts = t.UTC()
		if ts.Before(f.From) || !ts.Before(f.Until) {
			return true
		}
	}
	id, name, stream := values["container_id"], values["container_name"], values["stream"]
	if id != "" && (!containerDirectory.MatchString("container-"+id) || s.standalone != "" && id != s.standalone) ||
		len(name) > 1024 || stream != "" && stream != "stdout" && stream != "stderr" && stream != "tty" {
		return false
	}
	if s.standalone != "" {
		id = s.standalone
	}
	if f.ContainerID != "" && id != f.ContainerID || f.ContainerName != "" && name != f.ContainerName || f.Stream != "" && stream != f.Stream ||
		f.Search != "" && !strings.Contains(strings.ToLower(values["message"]), f.Search) && !strings.Contains(strings.ToLower(string(line)), f.Search) {
		return true
	}
	s.stats.Matched++
	row := archiveRow{ArchiveEntry{Timestamp: ts}, s.stats.Scanned}
	if len(s.newest) == f.Limit {
		s.stats.Truncated = true
		if compareArchive(row, s.newest[0]) <= 0 {
			return true
		}
		heap.Pop(&s.newest)
	}
	if len(line) > archiveLineMax {
		s.stats.Truncated = true
		line = line[:archiveLineMax-len("…")]
		for !utf8.Valid(line) {
			line = line[:len(line)-1]
		}
		row.Line = string(line) + "…"
	} else {
		row.Line = string(line)
		row.Message = strings.Clone(values["message"])
	}
	// CSV cells may point into an oversized backing string.
	row.ContainerID, row.ContainerName, row.Stream = strings.Clone(id), strings.Clone(name), strings.Clone(stream)
	heap.Push(&s.newest, row)
	return true
}

type archiveRow struct {
	ArchiveEntry
	order int
}

func compareArchive(a, b archiveRow) int {
	return cmp.Or(a.Timestamp.Compare(b.Timestamp), cmp.Compare(a.order, b.order))
}

type archiveHeap []archiveRow

func (h archiveHeap) Len() int           { return len(h) }
func (h archiveHeap) Less(i, j int) bool { return compareArchive(h[i], h[j]) < 0 }
func (h archiveHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *archiveHeap) Push(x any)        { *h = append(*h, x.(archiveRow)) }
func (h *archiveHeap) Pop() any {
	last := len(*h) - 1
	row := (*h)[last]
	*h = (*h)[:last]
	return row
}

func (s *ArchiveSearch) Page() ArchivePage {
	page := s.stats
	rows := slices.Clone(s.newest)
	slices.SortFunc(rows, compareArchive)
	page.Entries = make([]ArchiveEntry, 0, len(rows))
	remaining := archivePageMax - 1024
	for i := len(rows) - 1; i >= 0; i-- {
		entry := rows[i].ArchiveEntry
		encoded, err := json.Marshal(entry)
		remaining -= len(encoded) + 1
		if err != nil || remaining < 0 {
			page.Truncated = true
			break
		}
		page.Entries = append(page.Entries, entry)
	}
	return page
}
