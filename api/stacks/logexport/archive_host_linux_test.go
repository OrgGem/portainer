package logexport

import (
	"io"
	"strings"
	"testing"
	"time"

	"github.com/portainer/portainer/api/filesystem"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestVisitArchiveRejectsLinksAndSpecialFiles(t *testing.T) {
	for _, mode := range []string{"day symlink", "file symlink", "hard link", "hard link during scan", "fifo"} {
		t.Run(mode, func(t *testing.T) {
			h := retentionHost(t)
			dir := strings.TrimSuffix(testPrefix+testStack, "/")
			base := dir + "/2026/12/"
			file := base + "08/21.jsonl"
			f := archiveTestFilter()
			if mode == "day symlink" {
				putExport(t, h, base+"07/21.jsonl", f.From, "wrong day")
				require.NoError(t, h.root.Symlink("07", base+"08"))
			} else {
				putExport(t, h, base+"08/other", f.From, "other file")
				switch mode {
				case "file symlink":
					require.NoError(t, h.root.Symlink("other", file))
				case "hard link":
					require.NoError(t, h.root.Link(base+"08/other", file))
				case "hard link during scan":
					putExport(t, h, file, f.From, "original")
				case "fifo":
					require.NoError(t, unix.Mkfifo(filesystem.JoinPaths(h.path, file), 0600))
				}
			}
			visited := false
			err := h.VisitArchive(t.Context(), dir, f.From, f.Until, func(time.Time, string, int64, io.Reader) error {
				visited = true
				require.Equal(t, "hard link during scan", mode)
				return h.root.Link(file, file+".other")
			})
			require.ErrorIs(t, err, ErrStorage)
			require.Equal(t, mode == "hard link during scan", visited)
		})
	}
}
