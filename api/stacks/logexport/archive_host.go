package logexport

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var archivePartition = regexp.MustCompile(`^([01][0-9]|2[0-3])(?:\.replay-[0-9a-f]{64})?\.(jsonl|csv|tsv|log)$`)

// ArchivePartition recognizes the exact file names emitted by Host writers.
func ArchivePartition(name string) (hour int, codec string, ok bool) {
	parts := archivePartition.FindStringSubmatch(name)
	if parts == nil {
		return 0, "", false
	}
	hour, _ = strconv.Atoi(parts[1])
	return hour, parts[2], true
}

// VisitArchive reads continuous exports, including handoff replay segments,
// from the private Local Host root. Enumerate only the requested UTC days and
// hours intersecting [from, until).
func (h *Host) VisitArchive(ctx context.Context, dir string, from, until time.Time, visit func(time.Time, string, int64, io.Reader) error) error {
	return h.VisitArchiveCodec(ctx, dir, "", from, until, visit)
}

// VisitArchiveCodec is like VisitArchive but, when codec is non-empty, only
// opens archive partitions matching that codec extension.
func (h *Host) VisitArchiveCodec(ctx context.Context, dir, codec string, from, until time.Time, visit func(time.Time, string, int64, io.Reader) error) error {
	if h == nil || h.root == nil {
		return ErrStorage
	}
	if !from.Before(until) || !fs.ValidPath(dir) || dir == "." || visit == nil {
		return ErrInvalid
	}
	codec = strings.ToLower(strings.TrimSpace(codec))
	const day = 24 * time.Hour
	for d := until.UTC().Add(-time.Nanosecond).Truncate(day); !d.Before(from.UTC().Truncate(day)); d = d.Add(-day) {
		if err := ctx.Err(); err != nil {
			return err
		}
		leaf, err := openExportDir(h.root, dir+d.Format("/2006/01/02"))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return ErrStorage
		}
		err = visitArchiveDay(ctx, leaf, d, codec, from, until, visit)
		_ = leaf.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func visitArchiveDay(ctx context.Context, root *os.Root, day time.Time, codec string, from, until time.Time, visit func(time.Time, string, int64, io.Reader) error) error {
	dir, err := root.Open(".")
	if err != nil {
		return ErrStorage
	}
	defer func() { _ = dir.Close() }()
	entries, err := dir.ReadDir(2049)
	if len(entries) > 2048 {
		return ErrLimit
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return ErrStorage
	}
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(b.Name(), a.Name()) })
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		hour, ext, ok := ArchivePartition(entry.Name())
		if !ok {
			continue
		}
		if codec != "" && ext != codec {
			continue
		}
		at := day.Add(time.Duration(hour) * time.Hour)
		if !at.Before(until) || !from.Before(at.Add(time.Hour)) {
			continue
		}
		if err := visitArchiveFile(root, dir, day, entry.Name(), visit); err != nil {
			return err
		}
	}
	return nil
}

// Recheck against the pinned directory before returning a sample. A writer
// may append to the active hour. Limit reads to the size seen at the start.
// Files pruned by retention between ReadDir and opening are skipped.
func visitArchiveFile(root *os.Root, dir *os.File, day time.Time, name string, visit func(time.Time, string, int64, io.Reader) error) error {
	before, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil || !singleArchiveFile(before) {
		return ErrStorage
	}
	file, err := openArchiveFile(root, dir, name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return ErrStorage
	}
	defer func() { _ = file.Close() }()
	opened, err := file.Stat()
	if err != nil || !singleArchiveFile(opened) || !os.SameFile(before, opened) || opened.Size() < before.Size() {
		return ErrStorage
	}
	visitErr := visit(day, name, before.Size(), io.LimitReader(file, before.Size()))
	after, err := root.Lstat(name)
	if err != nil || !singleArchiveFile(after) || !os.SameFile(opened, after) || after.Size() < before.Size() {
		return ErrStorage
	}
	return visitErr
}
