package logexport

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestVisitArchiveOnlyRequestedUTCDays(t *testing.T) {
	h := retentionHost(t)
	dir := strings.TrimSuffix(testPrefix+testStack, "/")
	from := time.Date(2026, 12, 31, 23, 0, 0, 0, time.UTC)
	until := time.Date(2027, 1, 3, 7, 0, 0, 0, time.FixedZone("local", 7*3600))
	replay := "01.replay-" + strings.Repeat("d", 64) + ".jsonl"
	for _, name := range []string{"2026/12/30/23.jsonl", "2026/12/31/23.csv", "2027/01/02/01.jsonl", "2027/01/02/" + replay, "2027/01/02/03.tsv", "2027/01/03/00.jsonl", "2027/01/02/24.tsv", "2027/01/02/01.replay-abc.jsonl", "2027/01/02/01.jsonl.partial", "2027/01/02/nested/02.csv"} {
		putExport(t, h, dir+"/"+name, from, name)
	}
	var seen []string
	visit := func(day time.Time, name string, size int64, src io.Reader) error {
		b, err := io.ReadAll(src)
		require.NoError(t, err)
		require.Equal(t, int64(len(b)), size)
		require.Equal(t, day.Format("2006/01/02/")+name, string(b))
		seen = append(seen, string(b))
		return nil
	}
	require.NoError(t, h.VisitArchive(t.Context(), dir, from, until, visit))
	require.Equal(t, []string{"2027/01/02/03.tsv", "2027/01/02/" + replay, "2027/01/02/01.jsonl", "2026/12/31/23.csv"}, seen)
	require.NoError(t, h.VisitArchive(t.Context(), dir+"/missing", from, until, visit))
	require.Len(t, seen, 4)
	require.ErrorIs(t, h.VisitArchive(t.Context(), "../invalid", from, until, visit), ErrInvalid)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, h.VisitArchive(ctx, dir, from, until, visit), context.Canceled)
	stop := errors.New("stop after first file")
	require.ErrorIs(t, h.VisitArchive(t.Context(), dir, from, until, func(time.Time, string, int64, io.Reader) error { return stop }), stop)
}

func TestVisitArchiveSnapshot(t *testing.T) {
	for _, mode := range []string{"append", "replace", "shrink", "remove"} {
		t.Run(mode, func(t *testing.T) {
			h := retentionHost(t)
			dir := strings.TrimSuffix(testPrefix+testStack, "/")
			file := dir + "/2026/12/08/21.jsonl"
			f := archiveTestFilter()
			putExport(t, h, file, f.From, "original")
			visited := false
			err := h.VisitArchive(t.Context(), dir, f.From, f.Until, func(_ time.Time, _ string, size int64, src io.Reader) error {
				visited = true
				require.EqualValues(t, len("original"), size)
				switch mode {
				case "append":
					out, err := h.root.OpenFile(file, os.O_WRONLY|os.O_APPEND, 0)
					require.NoError(t, err)
					_, err = out.WriteString("more")
					require.NoError(t, err)
					require.NoError(t, out.Close())
				case "replace":
					require.NoError(t, h.root.Rename(file, file+".old"))
					putExport(t, h, file, f.From, "replacement")
				case "shrink":
					require.NoError(t, h.root.WriteFile(file, nil, 0600))
					return nil
				case "remove":
					require.NoError(t, h.root.Remove(file))
				}
				body, err := io.ReadAll(src)
				require.NoError(t, err)
				require.Equal(t, "original", string(body))
				return nil
			})
			require.True(t, visited)
			if mode == "append" {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, ErrStorage)
			}
		})
	}
}

func TestVisitArchiveSkipsOutOfWindowCodecAndVanishedFiles(t *testing.T) {
	h := retentionHost(t)
	dir := strings.TrimSuffix(testPrefix+testStack, "/")
	from := time.Date(2026, 12, 8, 20, 0, 0, 0, time.UTC)
	until := time.Date(2026, 12, 8, 22, 0, 0, 0, time.UTC)

	// Valid partitions in the requested window.
	putExport(t, h, dir+"/2026/12/08/21.jsonl", from.Add(time.Hour), "hour-21")
	putExport(t, h, dir+"/2026/12/08/20.jsonl", from, "hour-20")
	// Out-of-window hour and wrong-codec file in the same UTC day replaced with
	// symlinks that would trigger ErrStorage if opened.
	require.NoError(t, h.root.Symlink("21.jsonl", dir+"/2026/12/08/01.jsonl"))
	require.NoError(t, h.root.Symlink("21.jsonl", dir+"/2026/12/08/21.csv"))

	var seen []string
	err := h.VisitArchiveCodec(t.Context(), dir, "jsonl", from, until, func(day time.Time, name string, _ int64, src io.Reader) error {
		b, err := io.ReadAll(src)
		require.NoError(t, err)
		seen = append(seen, name+":"+string(b))
		// Entries are visited in reverse lexical order, so 21.jsonl runs before
		// 20.jsonl. Simulate retention pruning 20.jsonl after ReadDir enumerated it.
		if name == "21.jsonl" {
			require.NoError(t, h.root.Remove(dir+"/2026/12/08/20.jsonl"))
		}
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, []string{"21.jsonl:hour-21"}, seen)
}
