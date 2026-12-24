package volumebrowser

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRelativeVolumePaths(t *testing.T) {
	require.NoError(t, ValidatePath("/", "test_sub1/test_sub_sub1/final_sub_directory"))
	require.NoError(t, ValidatePath("/report data", "tổng hợp/.cache"))
	require.NoError(t, ValidatePath("/", strings.Repeat("x/", 63)+"y"))
	require.NoError(t, ValidateFile("/logs", "audit 100%.json"))
	require.Error(t, ValidateFile("/", "folder/file"))
	for _, s := range []string{"", ".", "..", "sub/../x", "/etc", "a//b", "a/", "C:/temp", "a\\b", "a\x00", "foo\nbar", "a/ .", "a/.. ", "\xff", strings.Repeat("é", 128), strings.Repeat("a/", 64) + "b", strings.Repeat(strings.Repeat("a", 255)+"/", 16) + "b"} {
		require.Error(t, ValidatePath("/existing", s), "%q", s)
	}
	for _, s := range []string{"", ".", "data", "/etc/../var", "/../", "//", "/folder/", "/a\\b"} {
		require.Error(t, ValidatePath(s, "ok"), "%q", s)
	}
}

func TestDirectoryQuery(t *testing.T) {
	got, err := ParseDirectoryRequest("volumeID=stack_data&parent=%2Fdir&path=sub1%2Fsub2")
	require.NoError(t, err)
	require.Equal(t, DirectoryRequest{"stack_data", "/dir", "sub1/sub2"}, got)
	for _, raw := range []string{"path=a&parent=/", "volumeID=../x&path=a&parent=/", "volumeID=data&volumeID=other&parent=/&path=a", "volumeID=data&parent=/&path=a&path=b", "volumeID=data&parent=/&path=a&other=x", "volumeID=data&parent=/&path=%2E%2E%2Foutside", "volumeID=data&parent=/&path=ok&bad=%ZZ"} {
		_, err := ParseDirectoryRequest(raw)
		require.Error(t, err, raw)
	}
}

func TestParseExistingAndNewPaths(t *testing.T) {
	got, err := ParseExistingPath("/", true)
	require.NoError(t, err)
	require.Empty(t, got)

	got, err = ParseExistingPath("", true)
	require.NoError(t, err)
	require.Empty(t, got)

	_, err = ParseExistingPath("/", false)
	require.Error(t, err)
	_, err = ParseExistingPath("", false)
	require.Error(t, err)

	for input, want := range map[string]string{
		"file.txt":          "file.txt",
		"/file.txt":         "file.txt",
		"/sub/backup:1.log": "sub/backup:1.log",
		"sub/nested/a.conf": "sub/nested/a.conf",
	} {
		got, err := ParseExistingPath(input, false)
		require.NoError(t, err, input)
		require.Equal(t, want, got, input)
	}

	for _, bad := range []string{"//a", "/a/", "a/", "/a//b", ".", "..", "/..", "/a/../b", "a/./b", "/a\x00b", "\xff"} {
		_, err := ParseExistingPath(bad, true)
		require.Error(t, err, bad)
	}

	got, err = ParseNewPath("/sub/renamed.txt")
	require.NoError(t, err)
	require.Equal(t, "sub/renamed.txt", got)

	for _, bad := range []string{"/", "", "/a\\b", "/a\nb", "/ spaced ", "/a/ ."} {
		_, err := ParseNewPath(bad)
		require.Error(t, err, bad)
	}
}
