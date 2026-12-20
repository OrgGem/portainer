package logexport

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
	"time"
	"unicode/utf8"

	"github.com/segmentio/encoding/json"
	"github.com/stretchr/testify/require"
)

func archiveTestRule(codec string) Rule {
	return Rule{SourceID: "stack/42/1797000000", Definition: Definition{Parser: "text", Stream: "both", Format: Format{
		Codec: codec, Separator: ";", Fields: []Field{
			{"timestamp", "created_at", "timestamp", "", true},
			{"git_commit", "ignored", "string", "", false},
			{"container_id", "replica", "string", "", true},
			{"container_name", "instance", "string", "", true},
			{"stream", "channel", "string", "", true},
			{"message", "content", "string", "", true},
		},
	}}}
}

func archiveTestFilter() ArchiveFilter {
	from := time.Date(2026, 12, 8, 21, 37, 19, 0, time.UTC)
	return ArchiveFilter{From: from, Until: from.Add(2 * time.Hour), Limit: 100}
}

func TestArchiveSearchFilter(t *testing.T) {
	for _, codec := range []string{"JSONL", "CSV", "TSV"} {
		t.Run(codec, func(t *testing.T) {
			rule := archiveTestRule(codec)
			require.Equal(t, ArchiveFields{Time: true, ContainerID: true, ContainerName: true, Stream: true}, SearchableFields(rule))
			f := archiveTestFilter()
			f.ContainerID = strings.Repeat("ac", 32)
			f.ContainerName = "checkout-api-1"
			f.Stream = "stderr"
			f.Search = "LỖI [5].*"
			search, err := NewArchiveSearch(rule, f)
			require.NoError(t, err)
			ok := Event{Time: f.From, ContainerID: f.ContainerID, ContainerName: f.ContainerName, Stream: f.Stream, Message: "Lỗi [5].*;\t\"\"quoted\"\nline two"}
			for _, alter := range []func(*Event){
				func(e *Event) {},
				func(e *Event) { e.Time = f.From.Add(-time.Millisecond) },
				func(e *Event) { e.Time = f.Until.Add(-time.Millisecond) },
				func(e *Event) { e.Time = f.Until },
				func(e *Event) { e.ContainerID = strings.Repeat("ac", 31) + "ae" },
				func(e *Event) { e.ContainerName = "checkout-api-11" },
				func(e *Event) { e.Stream = "stdout" },
				func(e *Event) { e.Message = "Lỗi 5" },
			} {
				e := ok
				alter(&e)
				line, err := rule.Definition.Encode(e)
				require.NoError(t, err)
				require.NoError(t, search.Scan(t.Context(), e.Time, bytes.NewReader(line)))
			}
			page := search.Page()
			require.Equal(t, 8, page.Scanned)
			require.Zero(t, page.Skipped)
			require.False(t, page.Truncated)
			require.Equal(t, 2, page.Matched)
			require.Len(t, page.Entries, 2)
			require.Equal(t, f.Until.Add(-time.Millisecond), page.Entries[0].Timestamp)
			line, err := rule.Definition.Encode(ok)
			require.NoError(t, err)
			require.Equal(t, ArchiveEntry{f.From, f.ContainerID, f.ContainerName, f.Stream, strings.TrimSuffix(string(line), "\n"), ok.Message}, page.Entries[1])
		})
	}
}

func TestArchiveSearchStandaloneVectorJSONL(t *testing.T) {
	id := strings.Repeat("d7", 32)
	rule := Rule{SourceID: "container/" + id, Definition: Definition{Format: Format{Codec: "JSONL", Separator: ",", Fields: []Field{
		{"timestamp", "timestamp", "string", "", true},
		{"stream", "stream", "string", "", true},
		{"message", "message", "string", "", true},
	}}}}
	require.Equal(t, ArchiveFields{Time: true, ContainerID: true, Stream: true}, SearchableFields(rule))
	f := archiveTestFilter()
	f.ContainerID = id
	f.Stream = "stdout"
	f.Limit = 3
	search, err := NewArchiveSearch(rule, f)
	require.NoError(t, err)
	// A late replay file may interleave timestamps with the original file.
	first := "{\"timestamp\":\"2026-12-09T05:02:00.123456789+07:00\",\"stream\":\"stdout\",\"message\":\"GET / HTTP/1.1 200\"}\n"
	same := strings.ReplaceAll(first, "200", "404")
	later := strings.ReplaceAll(first, "05:02", "05:03")
	older := strings.ReplaceAll(first, "05:02", "05:01")
	hour := f.From.Add(time.Hour)
	require.NoError(t, search.Scan(t.Context(), hour, strings.NewReader(older+later+first)))
	require.Len(t, search.Page().Entries, 3)
	require.NoError(t, search.Scan(t.Context(), hour, strings.NewReader(same+older)))
	p := search.Page()
	require.True(t, p.Truncated)
	require.Equal(t, 5, p.Matched)
	require.Len(t, p.Entries, 3)
	require.Equal(t, id, p.Entries[0].ContainerID)
	require.Equal(t, time.Date(2026, 12, 8, 22, 3, 0, 123456789, time.UTC), p.Entries[0].Timestamp)
	require.Equal(t, same, p.Entries[1].Line+"\n")
	require.Equal(t, first, p.Entries[2].Line+"\n")
}

func TestArchiveSearchHourScopeAndInvalidFilters(t *testing.T) {
	rule := archiveTestRule("JSONL")
	rule.Definition.Format.Fields = []Field{
		{"app.datetime", "timestamp", "timestamp", "", true},
		{"app.container", "container_id", "string", "", true},
		{"stream", "stream", "string", "", false},
	}
	require.Equal(t, ArchiveFields{}, SearchableFields(rule))
	f := archiveTestFilter()
	for _, alter := range []func(*ArchiveFilter){
		func(f *ArchiveFilter) { f.ContainerID = strings.Repeat("a", 64) },
		func(f *ArchiveFilter) { f.ContainerName = "test" },
		func(f *ArchiveFilter) { f.Stream = "stdout" },
		func(f *ArchiveFilter) { f.Limit = 0 },
		func(f *ArchiveFilter) { f.Limit = 1001 },
		func(f *ArchiveFilter) { f.Until = f.From },
	} {
		bad := f
		alter(&bad)
		_, err := NewArchiveSearch(rule, bad)
		require.ErrorIs(t, err, ErrInvalid)
	}
	search, err := NewArchiveSearch(rule, f)
	require.NoError(t, err)
	require.NotNil(t, search.Page().Entries)
	for _, offset := range []int{-1, 0, 1, 2, 3} {
		hour := f.From.Add(time.Duration(offset) * time.Hour).In(time.FixedZone("local", 7*3600))
		require.NoError(t, search.Scan(t.Context(), hour, strings.NewReader("{\"timestamp\":\"2020-01-01T01:00:00Z\",\"container_id\":\"app\"}\n")))
	}
	page := search.Page()
	require.Len(t, page.Entries, 3)
	require.Empty(t, page.Entries[0].ContainerID)
	require.Equal(t, f.From.Truncate(time.Hour), page.Entries[2].Timestamp)
}

func TestArchiveSearchMalformedAndBounds(t *testing.T) {
	rule := archiveTestRule("JSONL")
	rule.Definition.Format.Fields = []Field{{"timestamp", "t", "timestamp", "", true}, {"message", "m", "string", "", true}}
	f := archiveTestFilter()
	f.Search = "find-me"
	search, err := NewArchiveSearch(rule, f)
	require.NoError(t, err)
	prefix := "{\"t\":\"2026-12-08T21:40:00Z\",\"m\":\""
	line := prefix + strings.Repeat("€", 6000) + "find-me\"}\n"
	bad := []string{"null", "{}", "[]", "{", prefix + "find-me\"}true", prefix + "find-me\",\"t\":\"2026-12-08T21:41:00Z\"}", "{\"t\":\"invalid\"}", "\xff", strings.Repeat("x", archiveRecordMax+1)}
	require.NoError(t, search.Scan(t.Context(), f.From, strings.NewReader(strings.Join(bad, "\n")+"\n"+line+prefix)))
	page := search.Page()
	require.Equal(t, len(bad)+2, page.Scanned)
	require.Equal(t, len(bad)+1, page.Skipped)
	require.True(t, page.Truncated)
	require.Len(t, page.Entries, 1)
	require.True(t, utf8.ValidString(page.Entries[0].Line))
	require.LessOrEqual(t, len(page.Entries[0].Line), archiveLineMax)
	require.True(t, strings.HasSuffix(page.Entries[0].Line, "…"))
	// Account for escaping when bounding the JSON response.
	escaped := prefix + strings.Repeat("<", 16000) + "find-me\"}\n"
	require.NoError(t, search.Scan(t.Context(), f.From, strings.NewReader(strings.Repeat(escaped, 30))))
	page = search.Page()
	require.Equal(t, 31, page.Matched)
	require.Less(t, len(page.Entries), 31)
	buf, err := json.Marshal(page)
	require.NoError(t, err)
	require.LessOrEqual(t, len(buf), archivePageMax)
}

func TestArchiveSearchVectorCSVAndCancellation(t *testing.T) {
	rule := archiveTestRule("CSV")
	rule.Definition.Format.Fields = []Field{{"timestamp", "ts", "timestamp", "", true}, {"message", "m", "string", "", true}}
	f := archiveTestFilter()
	s, err := NewArchiveSearch(rule, f)
	require.NoError(t, err)
	data := "\"2026-12-08T21:42:00Z\";\"line 1; \"\"hello\"\"\nline 2\"\r\n"
	require.NoError(t, s.Scan(t.Context(), f.From, strings.NewReader("one;two;three\nvalue;bare\"quote\n"+data+"\"incomplete\n")))
	p := s.Page()
	require.Equal(t, 3, p.Skipped)
	require.Len(t, p.Entries, 1)
	require.Equal(t, strings.TrimSuffix(data, "\r\n"), p.Entries[0].Line)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, s.Scan(ctx, f.From, strings.NewReader(data)), context.Canceled)
	broken := io.MultiReader(strings.NewReader(data), iotest.ErrReader(errors.ErrUnsupported))
	require.ErrorIs(t, s.Scan(t.Context(), f.From, broken), errors.ErrUnsupported)
}

func TestArchiveSearchPlainLog(t *testing.T) {
	rule := archiveTestRule("LOG")
	rule.Definition.Format.Fields = []Field{{"message", "message", "string", "", true}}
	require.Empty(t, SearchableFields(rule))
	f := archiveTestFilter()
	f.Search = "needle"
	s, err := NewArchiveSearch(rule, f)
	require.NoError(t, err)
	hour := f.From.UTC().Truncate(time.Hour)
	first := `  "Needle, unmatched`
	second := `{"timestamp":"2001-01-01T00:00:00Z","stream":"stdout","message":"needle"}`
	require.NoError(t, s.Scan(t.Context(), hour, strings.NewReader(first+"\nno match\n"+second+"\nneedle incomplete")))
	page := s.Page()
	require.Equal(t, 4, page.Scanned)
	require.Equal(t, 1, page.Skipped)
	require.Equal(t, []ArchiveEntry{{Timestamp: hour, Line: second}, {Timestamp: hour, Line: first}}, page.Entries)

	// Even a metadata source has no structured representation in this codec.
	rule.Definition.Format.Fields[0].Source = "stream"
	require.Empty(t, SearchableFields(rule))
	f.Stream = "stdout"
	_, err = NewArchiveSearch(rule, f)
	require.ErrorIs(t, err, ErrInvalid)
	f.Stream, f.ContainerID = "", strings.Repeat("a", 64)
	rule.SourceID = "container/" + f.ContainerID
	require.Equal(t, ArchiveFields{ContainerID: true}, SearchableFields(rule))
	s, err = NewArchiveSearch(rule, f)
	require.NoError(t, err)
	require.NoError(t, s.Scan(t.Context(), hour, strings.NewReader(first+"\n")))
	require.Equal(t, []ArchiveEntry{{Timestamp: hour, ContainerID: f.ContainerID, Line: first}}, s.Page().Entries)
}
