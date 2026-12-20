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
	volumeName     = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)
	errInvalidPath = errors.New("invalid volume path")
)

func ValidVolume(name string) bool {
	return len(name) <= 255 && volumeName.MatchString(name)
}

// ValidatePath keeps the existing, rooted browser location separate from the
// relative path to create. Never clean untrusted paths into a different target.
func ValidatePath(parent, relative string) error {
	if !strings.HasPrefix(parent, "/") || relative == "" {
		return errInvalidPath
	}
	full := relative
	if parent != "/" {
		full = parent[1:] + "/" + relative
	}
	if len(full) >= 4096 || strings.Count(full, "/") >= 64 || !utf8.ValidString(full) || strings.ContainsAny(full, "\\:") || strings.IndexFunc(full, unicode.IsControl) >= 0 {
		return errInvalidPath
	}
	for part := range strings.SplitSeq(full, "/") {
		if part == "" || part == "." || part == ".." || len(part) > 255 || strings.TrimSpace(part) != part {
			return errInvalidPath
		}
	}
	return nil
}

func ValidateFile(parent, name string) error {
	if strings.Contains(name, "/") {
		return errInvalidPath
	}
	return ValidatePath(parent, name)
}

type DirectoryRequest struct {
	Volume string
	Parent string
	Path   string
}

func ParseDirectoryRequest(rawQuery string) (DirectoryRequest, error) {
	q, err := url.ParseQuery(rawQuery)
	if err != nil || len(q) != 3 || len(q["volumeID"]) != 1 || len(q["parent"]) != 1 || len(q["path"]) != 1 {
		return DirectoryRequest{}, errInvalidPath
	}
	d := DirectoryRequest{Volume: q.Get("volumeID"), Parent: q.Get("parent"), Path: q.Get("path")}
	if !ValidVolume(d.Volume) || ValidatePath(d.Parent, d.Path) != nil {
		return DirectoryRequest{}, errInvalidPath
	}
	return d, nil
}
