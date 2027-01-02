package imagesync

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"slices"
	"strings"

	"github.com/segmentio/encoding/json"
)

// Image manifests and configurations are far below this. Layers are not read
// into memory.
const (
	smallEntry = 1 << 20
	block      = 512
)

type manifest struct {
	Config string
	Layers []string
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
			if err := json.NewDecoder(io.LimitReader(reader, smallEntry)).Decode(&manifests); err != nil {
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

// rewrite copies a tar, leaving out the entries in drop. With edit, small
// entries are passed through it first.
func rewrite(dst io.Writer, src io.Reader, drop map[string]bool, edit func(string, []byte) ([]byte, error)) error {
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
		var body io.Reader = reader
		if edit != nil && header.Typeflag == tar.TypeReg && header.Size <= smallEntry {
			data, err := io.ReadAll(reader)
			if err != nil {
				return err
			}
			if data, err = edit(header.Name, data); err != nil {
				return err
			}
			if data == nil {
				continue
			}
			header.Size, body = int64(len(data)), bytes.NewReader(data)
		}
		if err := writer.WriteHeader(header); err != nil {
			return err
		}
		if _, err := io.Copy(writer, body); err != nil {
			return err
		}
	}
	if err := writer.Close(); err != nil {
		return err
	}
	// Read the end of the stream, so that a sender is not cut off.
	_, err := io.Copy(io.Discard, src)
	return err
}

// familiar is the short form Docker shows for a reference.
func familiar(reference string) string {
	return strings.TrimPrefix(strings.TrimPrefix(reference, "docker.io/library/"), "docker.io/")
}

// restrictNames lets a load set only the allowed tags, whatever the sender put
// in the archive: a load moves a tag that already names another image.
func restrictNames(allowed []string) func(string, []byte) ([]byte, error) {
	permitted := func(name string) bool { return slices.Contains(allowed, familiar(name)) }
	return func(name string, data []byte) ([]byte, error) {
		switch name {
		case "repositories":
			return nil, nil
		case "manifest.json":
			var entries []map[string]any
			if err := json.Unmarshal(data, &entries); err != nil {
				return nil, err
			}
			for _, entry := range entries {
				tags, _ := entry["RepoTags"].([]any)
				entry["RepoTags"] = slices.DeleteFunc(tags, func(tag any) bool {
					text, _ := tag.(string)
					return !permitted(text)
				})
			}
			return json.Marshal(entries)
		case "index.json":
			var index map[string]any
			if err := json.Unmarshal(data, &index); err != nil {
				return nil, err
			}
			manifests, _ := index["manifests"].([]any)
			for _, item := range manifests {
				entry, _ := item.(map[string]any)
				annotations, _ := entry["annotations"].(map[string]any)
				full, _ := annotations["io.containerd.image.name"].(string)
				if !permitted(full) {
					delete(annotations, "io.containerd.image.name")
					delete(annotations, "org.opencontainers.image.ref.name")
				}
			}
			return json.Marshal(index)
		}
		return data, nil
	}
}
