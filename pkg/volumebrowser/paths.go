// Package volumebrowser validates volume-relative operations at both ends of
// the Portainer-to-Agent connection.
package volumebrowser

import (
	"errors"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	volumeName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)
	// ErrInvalidPath is returned when a caller supplies a malformed or unsafe
	// volume-relative path.
	ErrInvalidPath = errors.New("invalid volume path")
)

func ValidVolume(name string) bool {
	return len(name) <= 255 && volumeName.MatchString(name)
}

// ValidatePath keeps the existing, rooted browser location separate from the
// relative path to create. Never clean untrusted paths into a different target.
func ValidatePath(parent, relative string) error {
	if !strings.HasPrefix(parent, "/") || relative == "" {
		return ErrInvalidPath
	}
	full := relative
	if parent != "/" {
		full = parent[1:] + "/" + relative
	}
	if len(full) >= 4096 || strings.Count(full, "/") >= 64 || !utf8.ValidString(full) || strings.ContainsAny(full, "\\:") || strings.IndexFunc(full, unicode.IsControl) >= 0 {
		return ErrInvalidPath
	}
	for part := range strings.SplitSeq(full, "/") {
		if part == "" || part == "." || part == ".." || len(part) > 255 || strings.TrimSpace(part) != part {
			return ErrInvalidPath
		}
	}
	return nil
}

func ValidateFile(parent, name string) error {
	if strings.Contains(name, "/") {
		return ErrInvalidPath
	}
	return ValidatePath(parent, name)
}

// ParseExistingPath validates a volume-relative path referring to an existing
// entry (used by ls, get, delete, and the source of rename). Leading "/" is
// optional because the Portainer UI omits it for root-level files. When
// allowRoot is true, "/" (or "") resolves to "".
func ParseExistingPath(raw string, allowRoot bool) (string, error) {
	if raw == "" || raw == "/" {
		if allowRoot {
			return "", nil
		}
		return "", ErrInvalidPath
	}
	trimmed := strings.TrimPrefix(raw, "/")
	if trimmed == "" || strings.HasPrefix(trimmed, "/") || strings.HasSuffix(trimmed, "/") {
		return "", ErrInvalidPath
	}
	if len(trimmed) >= 4096 || strings.Count(trimmed, "/") >= 64 || !utf8.ValidString(trimmed) || strings.ContainsRune(trimmed, 0) {
		return "", ErrInvalidPath
	}
	for part := range strings.SplitSeq(trimmed, "/") {
		if part == "" || part == "." || part == ".." || len(part) > 255 {
			return "", ErrInvalidPath
		}
	}
	return trimmed, nil
}

// ParseNewPath validates a volume-relative destination path for rename.
// Leading "/" is optional and the volume root itself is never valid.
func ParseNewPath(raw string) (string, error) {
	trimmed, err := ParseExistingPath(raw, false)
	if err != nil {
		return "", err
	}
	if strings.ContainsAny(trimmed, "\\") || strings.IndexFunc(trimmed, unicode.IsControl) >= 0 {
		return "", ErrInvalidPath
	}
	for part := range strings.SplitSeq(trimmed, "/") {
		if strings.TrimSpace(part) != part {
			return "", ErrInvalidPath
		}
	}
	return trimmed, nil
}

type DirectoryRequest struct {
	Volume string
	Parent string
	Path   string
}

func ParseDirectoryRequest(rawQuery string) (DirectoryRequest, error) {
	q, err := url.ParseQuery(rawQuery)
	if err != nil || len(q) != 3 || len(q["volumeID"]) != 1 || len(q["parent"]) != 1 || len(q["path"]) != 1 {
		return DirectoryRequest{}, ErrInvalidPath
	}
	d := DirectoryRequest{Volume: q.Get("volumeID"), Parent: q.Get("parent"), Path: q.Get("path")}
	if !ValidVolume(d.Volume) || ValidatePath(d.Parent, d.Path) != nil {
		return DirectoryRequest{}, ErrInvalidPath
	}
	return d, nil
}
