package imagesync

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/segmentio/encoding/json"
)

const (
	// Image manifests are far below this. Layers are not read into memory.
	maxMetadata = 4 << 20
	block       = 512
)

type manifest struct {
	Config   string
	RepoTags []string
	Layers   []string
	// LayerSources is kept as it is: it names no tag.
	LayerSources json.RawMessage `json:",omitempty"`
}

// planExport reads one export and returns the layer files to leave out, given
// that the destination holds the first `shared` layers, and the size of what is
// left to send.
func planExport(r io.Reader, shared int) (map[string]bool, int64, error) {
	sizes := map[string]int64{}
	var manifests []manifest
	reader := tar.NewReader(r)
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, 0, err
		}
		sizes[header.Name] = header.Size
		if header.Name == "manifest.json" {
			if err := json.NewDecoder(io.LimitReader(reader, maxMetadata)).Decode(&manifests); err != nil {
				return nil, 0, err
			}
		}
	}
	if len(manifests) != 1 {
		return nil, 0, errors.New("unexpected image export")
	}
	drop := dropped(manifests[0].Layers, shared)
	// A header block for each file, its content in whole blocks, and the two
	// blocks that end the archive.
	total := int64(2 * block)
	for name, size := range sizes {
		if !drop[name] {
			total += block + (size+block-1)/block*block
		}
	}
	return drop, total, nil
}

// dropped is the set of the first `shared` layer files, less any that a later
// layer uses again.
func dropped(layers []string, shared int) map[string]bool {
	shared = min(max(shared, 0), len(layers))
	drop := map[string]bool{}
	for _, name := range layers[:shared] {
		drop[name] = true
	}
	for _, name := range layers[shared:] {
		delete(drop, name)
	}
	return drop
}

// without copies a tar, leaving out the entries in drop.
func without(dst io.Writer, src io.Reader, drop map[string]bool) error {
	reader, writer := tar.NewReader(src), tar.NewWriter(dst)
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if drop[header.Name] {
			continue
		}
		if err := writer.WriteHeader(header); err != nil {
			return err
		}
		if _, err := io.Copy(writer, reader); err != nil {
			return err
		}
	}
	return finish(writer, src)
}

// finish ends the archive and reads the rest of the source, so that a sender is
// not cut off.
func finish(writer *tar.Writer, src io.Reader) error {
	if err := writer.Close(); err != nil {
		return err
	}
	_, err := io.Copy(io.Discard, src)
	return err
}

// The files of an image export, by the layout of current and of older Docker.
// Names are matched as they are written: a name that only resolves to one of
// these, such as ./manifest.json, is refused.
var (
	exportFile = regexp.MustCompile(`^(manifest\.json|index\.json|oci-layout|repositories|blobs/(sha256|sha512)/[a-f0-9]+|[a-f0-9]{64}\.json|[a-f0-9]{64}/(VERSION|json|layer\.tar))$`)
	exportDir  = regexp.MustCompile(`^(blobs|blobs/(sha256|sha512)|[a-f0-9]{64})/?$`)
	// Older Docker links a layer that two images have.
	layerFile = regexp.MustCompile(`^[a-f0-9]{64}/layer\.tar$`)
	layerLink = regexp.MustCompile(`^\.\./[a-f0-9]{64}/layer\.tar$`)
)

// restrictTags copies an export so that loading it can set only the allowed
// tags, whatever the sender put in it: a load moves a tag that already names
// another image. Everything Docker takes a tag from is rewritten, and anything
// that is not part of an export is refused.
func restrictTags(dst io.Writer, src io.Reader, allowed []string) error {
	reader, writer := tar.NewReader(src), tar.NewWriter(dst)
	seen := map[string]bool{}
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		name := header.Name
		switch {
		case header.Typeflag == tar.TypeDir && exportDir.MatchString(name):
		case header.Typeflag == tar.TypeReg && exportFile.MatchString(name):
		case header.Typeflag == tar.TypeSymlink && layerFile.MatchString(name) && layerLink.MatchString(header.Linkname):
		default:
			return fmt.Errorf("the archive has an unexpected entry %q", name)
		}
		if seen[name] {
			return fmt.Errorf("the archive has %q twice", name)
		}
		seen[name] = true
		// The legacy list of tags is not needed next to manifest.json.
		if name == "repositories" {
			continue
		}
		// Carry nothing else of the sender's header over.
		out := &tar.Header{Typeflag: header.Typeflag, Name: name, Linkname: header.Linkname, Mode: header.Mode & 0o777, ModTime: header.ModTime}
		var body io.Reader = reader
		if header.Typeflag == tar.TypeReg {
			out.Size = header.Size
			if name == "manifest.json" || name == "index.json" {
				if header.Size > maxMetadata {
					return fmt.Errorf("%s of the archive is too large", name)
				}
				data, err := io.ReadAll(reader)
				if err != nil {
					return err
				}
				if name == "manifest.json" {
					data, err = restrictManifest(data, allowed)
				} else {
					data, err = restrictIndex(data, allowed)
				}
				if err != nil {
					return err
				}
				out.Size, body = int64(len(data)), bytes.NewReader(data)
			}
		}
		if err := writer.WriteHeader(out); err != nil {
			return err
		}
		if out.Size > 0 {
			if _, err := io.Copy(writer, body); err != nil {
				return err
			}
		}
	}
	// Without it, Docker would read the older layout's files instead.
	if !seen["manifest.json"] {
		return errors.New("the archive has no manifest.json")
	}
	return finish(writer, src)
}

// familiar is the short form Docker shows for a reference.
func familiar(reference string) string {
	return strings.TrimPrefix(strings.TrimPrefix(reference, "docker.io/library/"), "docker.io/")
}

// restrictManifest writes the manifest anew, with the fields named here only.
func restrictManifest(data []byte, allowed []string) ([]byte, error) {
	var entries []manifest
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, err
	}
	for i := range entries {
		entries[i].RepoTags = slices.DeleteFunc(entries[i].RepoTags, func(tag string) bool {
			return !slices.Contains(allowed, familiar(tag))
		})
	}
	return json.Marshal(entries)
}

type index struct {
	SchemaVersion int             `json:"schemaVersion"`
	MediaType     string          `json:"mediaType,omitempty"`
	Manifests     []indexManifest `json:"manifests"`
}

type indexManifest struct {
	MediaType   string            `json:"mediaType,omitempty"`
	Digest      string            `json:"digest"`
	Size        int64             `json:"size,omitempty"`
	Platform    json.RawMessage   `json:"platform,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty"`
}

// The annotations a load takes the name of an image from.
const (
	nameAnnotation = "io.containerd.image.name"
	refAnnotation  = "org.opencontainers.image.ref.name"
)

// restrictIndex writes the index anew, naming only what may be named.
func restrictIndex(data []byte, allowed []string) ([]byte, error) {
	var content index
	if err := json.Unmarshal(data, &content); err != nil {
		return nil, err
	}
	for _, item := range content.Manifests {
		if !slices.Contains(allowed, familiar(item.Annotations[nameAnnotation])) {
			delete(item.Annotations, nameAnnotation)
			delete(item.Annotations, refAnnotation)
		}
	}
	return json.Marshal(content)
}
