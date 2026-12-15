package runs

import (
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/portainer/portainer/pkg/libstack"
)

// A Compose context is relative to the Compose file. A Dockerfile is relative
// to its context, and may be a sibling if both are in the reviewed checkout.
func buildSource(root, entry string, raw any) *libstack.BuildSource {
	contextPath, dockerfile := ".", "Dockerfile"
	switch b := raw.(type) {
	case string:
		contextPath = b
	case map[string]any:
		if v, ok := b["context"]; ok {
			contextPath, _ = v.(string)
		}
		if v, ok := b["dockerfile"]; ok {
			dockerfile, _ = v.(string)
		}
		// Extra input sources are not covered by this single-context review.
		for _, key := range []string{"dockerfile_inline", "additional_contexts", "ssh", "secrets", "cache_from", "cache_to"} {
			if b[key] != nil {
				return nil
			}
		}
	default:
		return nil
	}

	resolve := func(base, name string, dir bool) string {
		if name == "" || path.IsAbs(name) || strings.HasPrefix(name, "~") || strings.HasPrefix(name, "github.com/") || strings.HasPrefix(name, "git@") || strings.ContainsAny(name, ":\\$\x00\r\n") {
			return ""
		}
		rel := path.Join(base, name)
		if !fs.ValidPath(rel) {
			return ""
		}
		f, err := os.OpenInRoot(root, rel)
		if err != nil {
			return ""
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil || (dir && !info.IsDir()) || (!dir && !info.Mode().IsRegular()) {
			return ""
		}
		return rel
	}
	ctx := resolve(path.Dir(entry), contextPath, true)
	if ctx == "" {
		return nil
	}
	file := resolve(ctx, dockerfile, false)
	if file == "" {
		return nil
	}
	return &libstack.BuildSource{Context: ctx, Dockerfile: file}
}
