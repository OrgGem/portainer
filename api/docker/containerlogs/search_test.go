package containerlogs

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var start = time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)

func stamp(second int) string {
	return start.Add(time.Duration(second)*time.Second).Format("2006-01-02T15:04:05.000000000Z07:00") + " "
}

func frame(stream byte, payload string) []byte {
	header := []byte{stream, 0, 0, 0, 0, 0, 0, 0}
	binary.BigEndian.PutUint32(header[4:], uint32(len(payload)))

	return append(header, payload...)
}

func stdout(second int, text string) []byte { return frame(1, stamp(second)+text+"\n") }

func readAll(t *testing.T, data []byte, tty bool) []Line {
	t.Helper()

	var lines []Line
	require.NoError(t, Read(bytes.NewReader(data), tty, func(l Line) bool {
		lines = append(lines, l)

		return true
	}))

	return lines
}

func texts(lines []Line) []string {
	out := []string{}
	for _, l := range lines {
		out = append(out, l.Text)
	}

	return out
}

func TestReadFramesBySize(t *testing.T) {
	t.Parallel()

	// A payload of exactly 10 bytes puts a newline byte in the frame header.
	data := bytes.Join([][]byte{
		frame(1, "123456789\n"),
		stdout(1, "ABCDEFGHI"),
		stdout(2, ""),
		frame(2, stamp(3)+"to stderr\n"),
		stdout(4, strings.Repeat("y", 265)),
	}, nil)

	lines := readAll(t, data, false)

	require.Equal(t, []string{"123456789", "ABCDEFGHI", "", "to stderr", strings.Repeat("y", 265)}, texts(lines))
	assert.Empty(t, lines[0].Time)
	assert.Equal(t, strings.TrimSpace(stamp(1)), lines[1].Time)
	assert.Equal(t, StreamStderr, lines[3].Stream)
}

func TestReadJoinsSplitLinesWithoutTheirRepeatedTimestamps(t *testing.T) {
	t.Parallel()

	first, second := strings.Repeat("a", dockerChunk), strings.Repeat("b", 100)
	data := bytes.Join([][]byte{
		frame(1, stamp(1)+first),
		frame(2, stamp(2)+"between\n"),
		frame(1, stamp(1)+second+"\n"),
		frame(1, stamp(3)+"unterminated"),
	}, nil)

	lines := readAll(t, data, false)

	require.Equal(t, []string{"between", first + second, "unterminated"}, texts(lines))

	tty := readAll(t, []byte(stamp(1)+first+stamp(1)+second+"\r\n"+stamp(2)+"next\r\n"), true)
	require.Equal(t, []string{first + second, "next"}, texts(tty))
	assert.Equal(t, StreamTTY, tty[0].Stream)
}

func TestReadCutsVeryLongLines(t *testing.T) {
	t.Parallel()

	var data []byte
	for range 6 {
		data = append(data, frame(1, stamp(1)+strings.Repeat("x", dockerChunk))...)
	}
	data = append(data, frame(1, stamp(1)+"end\n")...)
	data = append(data, stdout(2, "next")...)

	lines := readAll(t, data, false)

	require.Len(t, lines, 2)
	assert.Len(t, lines[0].Text, maxLineBytes)
	assert.True(t, lines[0].Truncated)
	assert.Equal(t, "next", lines[1].Text)

	tty := readAll(t, []byte(stamp(1)+strings.Repeat("x", 300<<10)+"\n"+stamp(2)+"next\n"), true)
	require.Len(t, tty, 2)
	assert.Len(t, tty[0].Text, maxLineBytes)
	assert.True(t, tty[0].Truncated)
	assert.Equal(t, "next", tty[1].Text)
}

func TestReadReportsDockerErrors(t *testing.T) {
	t.Parallel()

	keep := func(Line) bool { return true }
	require.ErrorContains(t, Read(bytes.NewReader(frame(3, "Error grabbing logs")), false, keep), "Error grabbing logs")
	require.Error(t, Read(strings.NewReader("not a multiplexed stream"), false, keep))
}

// source serves the same stream for every call and records the options.
type source struct {
	data    []byte
	stall   bool
	options []container.LogsOptions
}

func (s *source) ContainerLogs(ctx context.Context, _ string, options container.LogsOptions) (io.ReadCloser, error) {
	s.options = append(s.options, options)
	var r io.Reader = bytes.NewReader(s.data)
	if s.stall {
		r = io.MultiReader(r, stalled{ctx})
	}

	return io.NopCloser(r), nil
}

type stalled struct{ ctx context.Context }

func (s stalled) Read([]byte) (int, error) {
	<-s.ctx.Done()

	return 0, s.ctx.Err()
}

// numbered returns lines 1 to n, one per second, with an error every tenth line.
func numbered(n int) []byte {
	var data []byte
	for i := 1; i <= n; i++ {
		level := "info"
		if i%10 == 0 {
			level = "\x1b[31mERROR\x1b[0m timeout"
		}
		data = append(data, stdout(i, fmt.Sprintf("%d %s", i, level))...)
	}

	return data
}

func numbers(res Result) []string {
	out := []string{}
	for _, l := range res.Lines {
		n, _, _ := strings.Cut(l.Text, " ")
		if l.Gap {
			out = append(out, "|")
		}
		out = append(out, n)
	}

	return out
}

func search(t *testing.T, s *source, q Query) Result {
	t.Helper()

	res, err := Search(t.Context(), s, "id", false, q, time.Minute)
	require.NoError(t, err)

	return res
}

func TestSearchLimitsMatchesAndNotScannedLines(t *testing.T) {
	t.Parallel()

	s := &source{data: numbered(100)}

	res := search(t, s, Query{Keyword: "error TIMEOUT", Limit: 3})

	assert.Equal(t, []string{"80", "|", "90", "|", "100"}, numbers(res))
	assert.Equal(t, 3, res.Matches)
	assert.Equal(t, 10, res.Found)
	assert.Equal(t, 100, res.Scanned)
	assert.True(t, res.More)
	assert.True(t, res.Lines[0].Match)
	assert.Empty(t, res.Next)
	assert.Empty(t, s.options[0].Tail, "a keyword search must not be cut by tail")
}

func TestSearchOldestFirstStopsEarlyAndResumes(t *testing.T) {
	t.Parallel()

	res := search(t, &source{data: numbered(100)}, Query{Keyword: "error", Limit: 2, Context: 1, OldestFirst: true})

	assert.Equal(t, []string{"9", "10", "11", "|", "19", "20", "21"}, numbers(res))
	assert.Equal(t, 21, res.Scanned)
	assert.True(t, res.More)
	assert.Equal(t, start.Add(20*time.Second+time.Nanosecond).Format(time.RFC3339Nano), res.Next)
}

func TestSearchContextFollowsTheKeptMatches(t *testing.T) {
	t.Parallel()

	res := search(t, &source{data: numbered(45)}, Query{Keyword: "error", Limit: 2, Context: 2})

	assert.Equal(t, []string{"28", "29", "30", "31", "32", "|", "38", "39", "40", "41", "42"}, numbers(res))
	matched := []string{}
	for _, l := range res.Lines {
		if l.Match {
			matched = append(matched, l.Text[:2])
		}
	}
	assert.Equal(t, []string{"30", "40"}, matched)

	// Overlapping context is returned once.
	res = search(t, &source{data: numbered(25)}, Query{Keyword: "error", Limit: 5, Context: 6})
	assert.Len(t, res.Lines, 22)
	assert.Equal(t, "4", numbers(res)[0])
}

func TestSearchExcludesAndReturnsLastLines(t *testing.T) {
	t.Parallel()

	res := search(t, &source{data: numbered(20)}, Query{Keyword: "!info", Limit: 10})
	assert.Equal(t, []string{"10", "|", "20"}, numbers(res))

	res = search(t, &source{data: numbered(20)}, Query{Until: start.Add(time.Hour), Limit: 3})
	assert.Equal(t, []string{"18", "19", "20"}, numbers(res))
	assert.False(t, res.Lines[0].Match)
}

func TestSearchUsesTailOnlyWhenNothingNarrowsTheRange(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		query Query
		tail  string
	}{
		"last lines":   {Query{Limit: 7}, "7"},
		"since":        {Query{Limit: 7, Since: start}, "7"},
		"until":        {Query{Limit: 7, Until: start}, ""},
		"keyword":      {Query{Limit: 7, Keyword: "x"}, ""},
		"oldest first": {Query{Limit: 7, Since: start, OldestFirst: true}, ""},
	} {
		s := &source{data: numbered(1)}
		search(t, s, test.query)
		assert.Equal(t, test.tail, s.options[0].Tail, name)
		assert.True(t, s.options[0].Timestamps, name)
		assert.Equal(t, test.tail == "", test.query.Scans(), name)
	}
}

func TestSearchReturnsWhatItReadWhenTheBudgetRunsOut(t *testing.T) {
	t.Parallel()

	res, err := Search(t.Context(), &source{data: numbered(30), stall: true}, "id", false, Query{Keyword: "error", Limit: 10}, 50*time.Millisecond)

	require.NoError(t, err)
	assert.True(t, res.Partial)
	assert.Equal(t, []string{"10", "|", "20", "|", "30"}, numbers(res))
	assert.Equal(t, start.Add(30*time.Second+time.Nanosecond).Format(time.RFC3339Nano), res.Next)

	_, err = Search(t.Context(), &source{stall: true}, "id", false, Query{Keyword: "error", Limit: 10}, 50*time.Millisecond)
	require.ErrorIs(t, err, ErrNothingScanned)

	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = Search(canceled, &source{stall: true}, "id", false, Query{Limit: 10}, time.Minute)
	require.ErrorIs(t, err, context.Canceled)
}

func TestSearchBoundsTheResultSize(t *testing.T) {
	t.Parallel()

	var data []byte
	for i := range 400 {
		data = append(data, stdout(i, strings.Repeat("z", 30<<10))...)
	}

	res := search(t, &source{data: data}, Query{Keyword: "z", Limit: MaxLimit})

	size := 0
	for _, l := range res.Lines {
		size += len(l.Text)
	}
	assert.LessOrEqual(t, size, maxResultBytes)
	assert.True(t, res.More)
	assert.Equal(t, 400, res.Found)
}

func TestOldestReadsOnlyTheFirstLine(t *testing.T) {
	t.Parallel()

	oldest, err := Oldest(t.Context(), &source{data: numbered(5)}, "id", false)

	require.NoError(t, err)
	assert.Equal(t, strings.TrimSpace(stamp(1)), oldest)
}
