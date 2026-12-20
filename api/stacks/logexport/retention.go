package logexport

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
)

// Policies are scoped to a Host destination. An absent policy never expires
// files. Zero exempts one stream from an otherwise active policy.
type RetentionPolicy struct {
	ContinuousDays int
	ManualDays     int
	UpdatedBy      portainer.UserID
	UpdatedAt      int64
}

func (p RetentionPolicy) Valid() bool {
	return p.ContinuousDays >= 0 && p.ContinuousDays <= 3650 && p.ManualDays >= 0 && p.ManualDays <= 3650 && (p.ContinuousDays > 0 || p.ManualDays > 0)
}

func (c Config) HasHost(id string) bool {
	return slices.ContainsFunc(c.Destinations, func(d Destination) bool { return d.ID == id && d.Kind == "Host" })
}

// Keep policy changes out of the normal draft writer. An environment admin
// editing a rule must not be able to activate deletion or shorten its TTL.
func SaveRetention(db dataservices.DataStore, env portainer.EndpointID, version int, id string, p *RetentionPolicy) error {
	key := []byte(fmt.Sprint(env))
	return db.Connection().UpdateTx(func(tx portainer.Transaction) error {
		c, err := read(tx, key)
		if err != nil {
			return err
		}
		if c.Version != version {
			return ErrConflict
		}
		if !c.HasHost(id) {
			return ErrInvalid
		}
		if p == nil {
			delete(c.Retention, id)
		} else {
			if !p.Valid() || p.UpdatedBy <= 0 {
				return ErrInvalid
			}
			if c.Retention == nil {
				c.Retention = make(map[string]RetentionPolicy)
			}
			c.Retention[id] = *p
		}
		c.Version++
		return tx.UpdateObject(Bucket, key, &c)
	})
}

type FileCount struct {
	Files int
	Bytes int64
}

func (c *FileCount) add(size int64) { c.Files++; c.Bytes += size }

type RetentionReport struct {
	CheckedAt                   int64
	Continuous, Manual, Removed FileCount
	Failed                      int
	Problem                     string `json:",omitempty"`
}

const idV4 = `[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}`

var (
	destinationID      = regexp.MustCompile("^" + idV4 + "$")
	stackDirectory     = regexp.MustCompile(`^stack-[1-9][0-9]*$`)
	containerDirectory = regexp.MustCompile(`^container-[a-f0-9]{64}$`)
	serviceName        = regexp.MustCompile(`^[a-zA-Z0-9_-][a-zA-Z0-9_.-]{0,127}$`)
	partition          = regexp.MustCompile(`^rule-` + idV4 + `/v[1-9][0-9]*/([0-9]{4}/[0-9]{2}/[0-9]{2}/[0-9]{2})(?:\.replay-[a-f0-9]{64})?\.(jsonl|csv|tsv|log)$`)
	manualFile         = regexp.MustCompile(`^rule-` + idV4 + `/v[1-9][0-9]*/manual/` + idV4 + `\.(json|jsonl|csv|tsv|log)$`)
)

// Recognize the writer's exact suffix, including old schema versions. The
// user-defined prefix may itself contain a segment named "manual" or "rule-*".
func expiredExport(name string, modified, now time.Time, p RetentionPolicy) (manual, expired bool) {
	parts := strings.Split(name, "/")
	n := len(parts)
	if n < 6 {
		return false, false
	}
	if parts[n-2] == "manual" {
		if p.ManualDays == 0 || modified.AddDate(0, 0, p.ManualDays).After(now) || !manualFile.MatchString(strings.Join(parts[n-4:], "/")) {
			return false, false
		}
		manual = true
		parts = parts[:n-4]
	} else {
		if n < 8 || p.ContinuousDays == 0 || modified.AddDate(0, 0, p.ContinuousDays).After(now) {
			return false, false
		}
		matches := partition.FindStringSubmatch(strings.Join(parts[n-6:], "/"))
		if matches == nil {
			return false, false
		}
		hour, err := time.Parse("2006/01/02/15", matches[1])
		if err != nil || hour.Add(time.Hour).AddDate(0, 0, p.ContinuousDays).After(now) {
			return false, false
		}
		parts = parts[:n-6]
	}
	return manual, validExportPrefix(parts)
}

func validExportPrefix(parts []string) bool {
	if stackDirectory.MatchString(parts[0]) {
		if len(parts) < 3 || !serviceName.MatchString(parts[len(parts)-1]) {
			return false
		}
		parts = parts[:len(parts)-1]
	} else if !containerDirectory.MatchString(parts[0]) {
		return false
	}
	for _, part := range parts[1:] {
		if !segment.MatchString(part) {
			return false
		}
	}
	return len(strings.Join(parts[1:], "/")) <= 256
}

// Descend through real directories only, including when a link would stay
// inside the root but point at a different destination.
func openExportDir(root *os.Root, dir string) (*os.Root, error) {
	if !fs.ValidPath(dir) || dir == "." {
		return nil, ErrStorage
	}
	parent := root
	for part := range strings.SplitSeq(dir, "/") {
		info, err := parent.Lstat(part)
		if err != nil || !info.IsDir() {
			if parent != root {
				_ = parent.Close()
			}
			if err != nil {
				return nil, err
			}
			return nil, ErrStorage
		}
		child, err := parent.OpenRoot(part)
		if parent != root {
			_ = parent.Close()
		}
		if err != nil {
			return nil, err
		}
		actual, err := child.Stat(".")
		if err != nil || !os.SameFile(info, actual) {
			_ = child.Close()
			return nil, ErrStorage
		}
		parent = child
	}
	return parent, nil
}

func (h *Host) checkExpired(dir *os.Root, prefix, name string, info fs.FileInfo, remove bool) (bool, error) {
	// The host directory is private to Portainer. Recheck file identity after
	// walking, and serialize the final check with handoff to Vector.
	parent, filename := path.Split(name)
	leaf, err := openExportDir(dir, strings.TrimSuffix(parent, "/"))
	if err != nil {
		return false, err
	}
	defer func() { _ = leaf.Close() }()
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, busy := h.recent[prefix+"/"+name]; busy {
		return false, nil
	}
	current, err := leaf.Lstat(filename)
	if err != nil {
		return false, err
	}
	if !current.Mode().IsRegular() || !os.SameFile(info, current) || current.Size() != info.Size() || !current.ModTime().Equal(info.ModTime()) {
		return false, nil
	}
	if remove {
		if err := leaf.Remove(filename); err != nil {
			return false, err
		}
	}
	return true, nil
}

// Retain scans just one destination, even when the export quota is exhausted.
// No names supplied by the client are used to select individual files.
func (h *Host) Retain(ctx context.Context, env portainer.EndpointID, id string, p RetentionPolicy, now time.Time, remove bool) (RetentionReport, error) {
	return h.retain(ctx, env, id, p, now, remove, true)
}

func (h *Host) retain(ctx context.Context, env portainer.EndpointID, id string, p RetentionPolicy, now time.Time, remove, remeasure bool) (RetentionReport, error) {
	report := RetentionReport{CheckedAt: now.Unix()}
	if h == nil {
		return report, ErrStorage
	}
	if env <= 0 || !destinationID.MatchString(id) || !p.Valid() {
		return report, ErrInvalid
	}
	prefix := fmt.Sprintf("env-%d/host-%s", env, id)
	dir, err := openExportDir(h.root, prefix)
	if errors.Is(err, fs.ErrNotExist) {
		return report, nil
	}
	if err != nil {
		return report, err
	}
	defer func() { _ = dir.Close() }()
	err = fs.WalkDir(dir.FS(), ".", func(name string, d fs.DirEntry, walkErr error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if walkErr != nil {
			report.Failed++
			return nil
		}
		if d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			report.Failed++
			return nil
		}
		manual, expired := expiredExport(name, info.ModTime().UTC(), now.UTC(), p)
		if !expired {
			return nil
		}
		ok, err := h.checkExpired(dir, prefix, name, info, remove)
		if err != nil {
			report.Failed++
			return nil
		}
		if !ok {
			return nil
		}
		if manual {
			report.Manual.add(info.Size())
		} else {
			report.Continuous.add(info.Size())
		}
		if remove {
			report.Removed.add(info.Size())
		}
		return nil
	})
	if remeasure && report.Removed.Files > 0 {
		h.measure()
	}
	return report, err
}
