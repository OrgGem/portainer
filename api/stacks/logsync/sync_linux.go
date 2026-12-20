package logsync

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const stateDir = ".portainer-logsync"

type segment struct {
	Name           string
	Size, Modified int64
	Inode          uint64
}

type manifest struct {
	Source, Date, SHA256, Pending, Projection string
	Segments                                  []segment
	Rows, Bytes                               int64
}

var hourFile = regexp.MustCompile(`^([01][0-9]|2[0-3])(?:\.replay-[0-9a-f]{64})?\.(jsonl|csv|tsv|log)$`)

func realDirectory(root *os.Root, dir string) error {
	prefix := ""
	for p := range strings.SplitSeq(dir, "/") {
		prefix = path.Join(prefix, p)
		info, err := root.Lstat(prefix)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return errors.New("expected an archive directory without links")
		}
	}
	return nil
}

func regular(root *os.Root, name string) (os.FileInfo, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 {
		return nil, errors.New("only regular, unlinked files are supported")
	}
	return info, nil
}

func readFile(root *os.Root, name string) (*os.File, error) {
	before, err := regular(root, name)
	if err != nil {
		return nil, err
	}
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	after, err := f.Stat()
	if err != nil || !os.SameFile(before, after) {
		f.Close()
		return nil, errors.New("file changed while opening")
	}
	return f, nil
}

func (j Job) segments(root *os.Root, day time.Time) ([]segment, error) {
	start, end := day.UTC(), day.AddDate(0, 0, 1).UTC()
	var segments []segment
	for date := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, time.UTC); date.Before(end); date = date.AddDate(0, 0, 1) {
		dir := path.Join(j.Directory, date.Format("2006/01/02"))
		err := realDirectory(root, dir)
		if err == nil {
			entries, err := fs.ReadDir(root.FS(), dir)
			if err != nil {
				return nil, err
			}
			for _, entry := range entries {
				match := hourFile.FindStringSubmatch(entry.Name())
				if match == nil || match[2] != strings.ToLower(j.Codec) {
					continue
				}
				hour, _ := time.Parse("2006/01/02/15", date.Format("2006/01/02")+"/"+match[1])
				if hour.Before(start) || !hour.Before(end) {
					continue
				}
				name := path.Join(dir, entry.Name())
				st, err := regular(root, name)
				if err != nil {
					return nil, err
				}
				segments = append(segments, segment{name, st.Size(), st.ModTime().UnixNano(), st.Sys().(*syscall.Stat_t).Ino})
				if len(segments) > 1024 {
					return nil, errors.New("too many archive segments")
				}
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	return segments, nil
}

func digest(f *os.File) (string, error) {
	h := sha256.New()
	_, err := io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), err
}

func (m manifest) save(dest *os.Root, dir *os.File, name string) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	tmp := name + ".tmp"
	if err = dest.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := dest.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer dest.Remove(tmp)
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return errors.New("cannot save sync manifest")
	}
	if err = dest.Rename(tmp, name); err != nil {
		return err
	}
	return dir.Sync()
}

var versionedRuleSource = regexp.MustCompile(`^(.*)/v[0-9]+/(UTC|Asia/Ho_Chi_Minh)$`)

func sameRuleDifferentVersion(a, b string) bool {
	if a == b {
		return false
	}
	ma := versionedRuleSource.FindStringSubmatch(a)
	mb := versionedRuleSource.FindStringSubmatch(b)
	return ma != nil && mb != nil && ma[1] == mb[1] && ma[2] == mb[2]
}

// Authorize replacements by source and checksum, including a crash between
// publishing the output and committing the final manifest.
func loadManifest(dest *os.Root, file, meta, source, date string) (manifest, bool, error) {
	var m manifest
	f, err := readFile(dest, meta)
	if err == nil {
		defer f.Close()
		if json.NewDecoder(io.LimitReader(f, 4<<20)).Decode(&m) != nil || m.Date != date {
			return m, false, errors.New("filename already belongs to another export")
		}
		if m.Source != source {
			if sameRuleDifferentVersion(m.Source, source) {
				return m, false, ErrRuleVersion
			}
			return m, false, errors.New("filename already belongs to another export")
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return m, false, err
	} else {
		m = manifest{Source: source, Date: date}
	}
	out, err := readFile(dest, file)
	if errors.Is(err, fs.ErrNotExist) {
		return m, false, nil
	}
	if err != nil {
		return m, false, err
	}
	defer out.Close()
	if m.SHA256 == "" && m.Pending == "" {
		return m, false, errors.New("refusing to replace an unmanaged file")
	}
	sum, err := digest(out)
	if err != nil || sum != m.SHA256 && sum != m.Pending {
		return m, false, errors.New("daily file was changed outside Portainer")
	}
	m.SHA256 = sum
	return m, true, nil
}

func covers(previous, current []segment) bool {
	sizes := map[string]int64{}
	for _, s := range current {
		sizes[s.Name] = s.Size
	}
	for _, s := range previous {
		if n, ok := sizes[s.Name]; !ok || n < s.Size {
			return false
		}
	}
	return true
}

// Vector appends to the active hour. A growing segment keeps the prefix
// we read. Include later bytes at the next run, without starving a busy log.
func sameSnapshot(before, after []segment) bool {
	if len(before) != len(after) {
		return false
	}
	for i, a := range before {
		b := after[i]
		if a != b && (a.Name != b.Name || a.Inode != b.Inode || a.Size >= b.Size) {
			return false
		}
	}
	return true
}

func (j Job) build(root *os.Root, segments []segment, tmp *os.File) (int64, string, error) {
	h := sha256.New()
	writer := bufio.NewWriterSize(io.MultiWriter(tmp, h), 128<<10)
	var rows int64
	for _, s := range segments {
		f, err := readFile(root, s.Name)
		if err != nil {
			return 0, "", err
		}
		reader := &io.LimitedReader{R: f, N: s.Size}
		n, err := j.copyRecords(writer, reader)
		f.Close()
		if err != nil {
			return 0, "", err
		}
		if reader.N != 0 {
			return 0, "", errors.New("archive truncated during sync")
		}
		rows += n
	}
	if err := writer.Flush(); err != nil {
		return 0, "", err
	}
	if err := tmp.Sync(); err != nil {
		return 0, "", err
	}
	return rows, hex.EncodeToString(h.Sum(nil)), nil
}

// Run accepts only a configured source directory and a calendar day. The
// destination must be a dedicated, private host bind. No archive writes.
func (j Job) Run(archive, output, date string, now time.Time) (Result, error) {
	res := Result{Date: date}
	if err := j.Validate(); err != nil {
		return res, err
	}
	root, err := os.OpenRoot(archive)
	if err != nil {
		return res, err
	}
	defer root.Close()
	dest, err := os.OpenRoot(output)
	if err != nil {
		return res, err
	}
	defer dest.Close()
	lock, err := dest.Open(".")
	if err != nil {
		return res, err
	}
	defer lock.Close()
	st, err := lock.Stat()
	if err != nil || st.Mode().Perm() != 0700 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return res, fmt.Errorf("use a dedicated host directory with mode 0700 owned by worker UID %d", os.Geteuid())
	}
	sourceRoot, err := root.Stat(".")
	if err != nil || os.SameFile(sourceRoot, st) {
		return res, errors.New("use a different directory from the archive")
	}
	// Do not flock the read-only /archive root directory: HostWorker (logstore)
	// holds LOCK_EX on that same volume root inode for its entire lifetime.
	// Concurrent archive mutations are safely detected via sameSnapshot().
	flags := syscall.LOCK_EX
	if date == "" {
		flags |= syscall.LOCK_NB
	}
	if err = syscall.Flock(int(lock.Fd()), flags); err != nil {
		return res, errors.New("daily directory busy or filesystem locking unavailable")
	}
	stateInfo, err := dest.Lstat(stateDir)
	if errors.Is(err, fs.ErrNotExist) {
		if _, err := lock.Readdirnames(1); err != io.EOF {
			return res, errors.New("choose an empty daily directory for initial setup")
		}
		if err := dest.Mkdir(stateDir, 0700); err != nil {
			return res, err
		}
		if err := lock.Sync(); err != nil {
			return res, err
		}
	} else if err != nil || !stateInfo.IsDir() || stateInfo.Mode().Perm() != 0700 || stateInfo.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return res, errors.New("expected a private daily sync state directory")
	}
	state, err := dest.Open(stateDir)
	if err != nil {
		return res, err
	}
	defer state.Close()
	if date == "" {
		// No partitions yet is valid. An inaccessible archive is not.
		if err := realDirectory(root, j.Directory); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return res, err
		}
		probeName := fmt.Sprintf("%s/.probe-%d", stateDir, now.UnixNano())
		probe, err := dest.OpenFile(probeName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return res, err
		}
		probe.Close()
		res.Status = "Ready"
		return res, dest.Remove(probeName)
	}
	day, err := j.Day(date, now)
	if err != nil {
		return res, err
	}
	res.Filename = j.Filename(day, j.Codec)
	meta := stateDir + "/" + res.Filename + ".json"
	source := fmt.Sprintf("%s/%s/%s", j.Archive, j.Directory, j.Timezone)
	old, exists, err := loadManifest(dest, res.Filename, meta, source, date)
	if err != nil {
		return res, err
	}
	list, err := j.segments(root, day)
	if err != nil {
		return res, err
	}
	if !covers(old.Segments, list) {
		return res, ErrArchiveExpired
	}
	if len(list) == 0 {
		res.Status = "No data"
		return res, nil
	}
	projection, _ := json.Marshal([]Trim{j.Left, j.Right})
	if j.delimitedToLog() {
		// Rebuild daily files that were published before single-cell decoding.
		projection = append(projection, "decode-single-cell"...)
	}
	key := fmt.Sprintf("%x", sha256.Sum256(projection))
	if exists && old.Pending == "" && old.Projection == key && slices.Equal(old.Segments, list) {
		res.Rows, res.Bytes, res.Status = old.Rows, old.Bytes, "Unchanged"
		return res, nil
	}
	var free unix.Statfs_t
	if err := unix.Fstatfs(int(lock.Fd()), &free); err != nil {
		return res, err
	}
	var needed uint64
	for _, s := range list {
		needed += uint64(s.Size)
	}
	if free.Bavail*uint64(free.Bsize) < needed+(1<<20) {
		return res, errors.New("insufficient free space for a temporary daily file")
	}
	tmpName := stateDir + "/" + res.Filename + ".partial"
	if err = dest.Remove(tmpName); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return res, err
	}
	tmp, err := dest.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return res, err
	}
	defer dest.Remove(tmpName)
	rows, sum, err := j.build(root, list, tmp)
	info, statErr := tmp.Stat()
	closeErr := tmp.Close()
	if err != nil {
		return res, err
	}
	if statErr != nil || closeErr != nil {
		return res, errors.New("cannot finish daily file")
	}
	current, err := j.segments(root, day)
	if err != nil || !sameSnapshot(list, current) {
		return res, errors.New("archive changed during sync, retry later")
	}
	res.Rows, res.Bytes = rows, info.Size()
	next := manifest{Source: source, Projection: key, Date: date, Pending: sum, SHA256: old.SHA256, Segments: list, Rows: rows, Bytes: info.Size()}
	if err = next.save(dest, state, meta); err != nil {
		return res, err
	}
	if exists {
		if _, _, err = loadManifest(dest, res.Filename, meta, source, date); err != nil {
			return res, err
		}
		err = dest.Rename(tmpName, res.Filename)
	} else {
		err = unix.Renameat2(int(state.Fd()), path.Base(tmpName), int(lock.Fd()), res.Filename, unix.RENAME_NOREPLACE)
	}
	if err != nil {
		return res, err
	}
	if err = lock.Sync(); err != nil {
		return res, err
	}
	next.SHA256, next.Pending = sum, ""
	if err = next.save(dest, state, meta); err != nil {
		return res, err
	}
	res.Status = "Published"
	return res, nil
}
