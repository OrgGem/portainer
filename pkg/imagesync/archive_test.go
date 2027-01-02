package imagesync

import (
	"archive/tar"
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

type entry struct {
	name, data, link string
	kind             byte
}

func build(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var out bytes.Buffer
	w := tar.NewWriter(&out)
	for _, e := range entries {
		header := &tar.Header{Name: e.name, Linkname: e.link, Typeflag: e.kind, Mode: 0o644}
		if header.Typeflag == 0 {
			header.Typeflag, header.Size = tar.TypeReg, int64(len(e.data))
		}
		require.NoError(t, w.WriteHeader(header))
		if header.Size > 0 {
			_, err := w.Write([]byte(e.data))
			require.NoError(t, err)
		}
	}
	require.NoError(t, w.Close())
	return out.Bytes()
}

func restrict(archive []byte) ([]byte, error) {
	var out bytes.Buffer
	err := restrictTags(&out, bytes.NewReader(archive), []string{tag})
	return out.Bytes(), err
}

const (
	goodManifest = `[{"Config":"blobs/sha256/ccc","RepoTags":["app:1"],"Layers":["blobs/sha256/aaa"]}]`
	evilManifest = `[{"Config":"blobs/sha256/ccc","RepoTags":["prod:1"],"Layers":["blobs/sha256/aaa"]}]`
	evilIndex    = `{"manifests":[{"annotations":{"io.containerd.image.name":"docker.io/library/prod:1"}}]}`
)

// A sender must not be able to set any tag but the expected ones.
func TestRestrictTagsCannotBeBypassed(t *testing.T) {
	manifest := entry{name: "manifest.json", data: goodManifest}
	padding := strings.Repeat(" ", maxMetadata)
	hex := strings.Repeat("a", 64)
	for name, entries := range map[string][]entry{
		"oversized manifest":      {{name: "manifest.json", data: evilManifest + padding}},
		"oversized index":         {manifest, {name: "index.json", data: evilIndex + padding}},
		"dot-slash manifest":      {manifest, {name: "./manifest.json", data: evilManifest}},
		"dot-slash index":         {manifest, {name: "./index.json", data: evilIndex}},
		"absolute manifest":       {manifest, {name: "/manifest.json", data: evilManifest}},
		"detour to manifest":      {manifest, {name: "blobs/../manifest.json", data: evilManifest}},
		"second manifest":         {manifest, {name: "manifest.json", data: evilManifest}},
		"linked manifest":         {{name: "blobs/sha256/ddd", data: evilManifest}, {name: "manifest.json", link: "blobs/sha256/ddd", kind: tar.TypeSymlink}},
		"hard linked manifest":    {{name: "blobs/sha256/ddd", data: evilManifest}, {name: "manifest.json", link: "blobs/sha256/ddd", kind: tar.TypeLink}},
		"link to a directory":     {manifest, {name: "blobs", link: ".", kind: tar.TypeSymlink}},
		"layer link out of place": {manifest, {name: hex + "/layer.tar", link: "../manifest.json", kind: tar.TypeSymlink}},
		"unknown file":            {manifest, {name: "extra", data: "x"}},
		"no manifest":             {{name: "index.json", data: evilIndex}},
	} {
		_, err := restrict(build(t, entries...))
		require.Error(t, err, name)
	}
}

// Docker matches JSON keys regardless of case, so what arrives is rewritten
// with known keys only.
func TestRestrictTagsRewritesMetadata(t *testing.T) {
	out, err := restrict(build(t,
		entry{name: "manifest.json", data: `[{"Config":"c","repotags":["prod:1","app:1"],"Layers":["l"],"Parent":"sha256:x","Extra":1}]`},
		entry{name: "index.json", data: `{"schemaVersion":2,"Manifests":[{"digest":"sha256:d","Annotations":{"io.containerd.image.name":"docker.io/library/prod:1","org.opencontainers.image.ref.name":"1"}}]}`},
		entry{name: "repositories", data: `{"prod":{"1":"x"}}`},
	))
	require.NoError(t, err)
	got := entries(t, out)
	require.JSONEq(t, `[{"Config":"c","RepoTags":["app:1"],"Layers":["l"]}]`, got["manifest.json"])
	require.JSONEq(t, `{"schemaVersion":2,"manifests":[{"digest":"sha256:d"}]}`, got["index.json"])
	require.NotContains(t, got, "repositories")
}

// Docker before version 25 exports directories per layer and links duplicates.
func TestRestrictTagsAcceptsTheLegacyLayout(t *testing.T) {
	first, second := strings.Repeat("a", 64), strings.Repeat("b", 64)
	out, err := restrict(build(t,
		entry{name: first + "/", kind: tar.TypeDir},
		entry{name: first + "/VERSION", data: "1.0"},
		entry{name: first + "/json", data: "{}"},
		entry{name: first + "/layer.tar", data: "layer"},
		entry{name: second + "/", kind: tar.TypeDir},
		entry{name: second + "/layer.tar", link: "../" + first + "/layer.tar", kind: tar.TypeSymlink},
		entry{name: first + ".json", data: "{}"},
		entry{name: "manifest.json", data: goodManifest},
		entry{name: "repositories", data: "{}"},
	))
	require.NoError(t, err)
	require.Contains(t, entries(t, out), second+"/layer.tar")
}
