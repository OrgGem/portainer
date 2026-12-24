package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/http/proxy/factory/utils"
	"github.com/portainer/portainer/api/http/security"
	httprequest "github.com/portainer/portainer/pkg/libhttp/request"
	"github.com/portainer/portainer/pkg/volumebrowser"
)

const (
	defaultLocalVolumesRoot          = "/var/lib/docker/volumes"
	defaultLocalMaxVolumeUploadBytes = int64(512 << 20) // 512 MiB
	maxLocalUploadPathFieldBytes     = int64(16 << 10)  // 16 KiB
	maxLocalRenamePayloadBytes       = int64(64 << 10)  // 64 KiB
)

var errLocalUploadTooLarge = errors.New("uploaded file exceeds maximum allowed size")

func isLocalDockerVolumeBrowserEndpoint(ep *portainer.Endpoint) bool {
	return ep != nil &&
		ep.Type == portainer.DockerEnvironment &&
		strings.HasPrefix(ep.URL, "unix://")
}

func maxLocalVolumeUploadBytes() int64 {
	for _, env := range []string{"PORTAINER_LOCAL_VOLUME_MAX_UPLOAD_BYTES", "PORTAINER_AGENT_MAX_UPLOAD_BYTES"} {
		raw := os.Getenv(env)
		if raw == "" {
			continue
		}
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
			return n
		}
	}
	return defaultLocalMaxVolumeUploadBytes
}

func localVolumeHostRoot(ep *portainer.Endpoint) string {
	if raw := strings.TrimSpace(os.Getenv("PORTAINER_LOCAL_VOLUME_HOST_ROOT")); raw != "" {
		return raw
	}
	endpointURL := os.Getenv("PORTAINER_METRICS_ENDPOINT_URL")
	if endpointURL == "" {
		endpointURL = "unix:///var/run/docker.sock"
	}
	if ep == nil || ep.Type != portainer.DockerEnvironment || ep.URL != endpointURL {
		return ""
	}
	return strings.TrimSpace(os.Getenv("PORTAINER_METRICS_HOST_ROOT"))
}

type localLimitedUploadReader struct {
	r         io.Reader
	remaining int64
}

func (l *localLimitedUploadReader) Read(p []byte) (int, error) {
	if l.remaining <= 0 {
		var extra [1]byte
		n, err := l.r.Read(extra[:])
		if n > 0 {
			return 0, errLocalUploadTooLarge
		}
		if err != nil {
			return 0, err
		}
		return 0, io.EOF
	}
	if int64(len(p)) > l.remaining {
		p = p[:l.remaining]
	}
	n, err := l.r.Read(p)
	l.remaining -= int64(n)
	return n, err
}

type localVolumeInspectInfo struct {
	Mountpoint string
	Options    map[string]string
}

func (t *Transport) inspectLocalVolume(ctx context.Context, volume string) (localVolumeInspectInfo, error) {
	if t.localVolumeInspect != nil {
		return t.localVolumeInspect(ctx, volume)
	}
	if t.dockerClientFactory == nil || t.endpoint == nil {
		return localVolumeInspectInfo{}, errors.New("docker client factory unavailable")
	}
	cli, err := t.dockerClientFactory.CreateClient(t.endpoint, "", nil)
	if err != nil {
		return localVolumeInspectInfo{}, err
	}
	defer cli.Close()
	vol, err := cli.VolumeInspect(ctx, volume)
	if err != nil {
		return localVolumeInspectInfo{}, err
	}
	if vol.Name != volume {
		return localVolumeInspectInfo{}, errors.New("unexpected volume name")
	}
	return localVolumeInspectInfo{
		Mountpoint: vol.Mountpoint,
		Options:    vol.Options,
	}, nil
}

func (t *Transport) resolveLocalVolumeRoot(r *http.Request, volume string) (string, *http.Response, error) {
	if !volumebrowser.ValidVolume(volume) {
		resp, err := textError(http.StatusBadRequest, "Invalid volume name")
		return "", resp, err
	}
	info, err := t.inspectLocalVolume(r.Context(), volume)
	mount := info.Mountpoint
	if err != nil || !filepath.IsAbs(mount) || filepath.Clean(mount) == "/" || filepath.Clean(mount) != mount {
		resp, respErr := textError(http.StatusNotFound, "Docker volume is unavailable on this host")
		return "", resp, respErr
	}

	candidates := []string{mount}
	customVolumesRoot := strings.TrimSpace(os.Getenv("PORTAINER_LOCAL_VOLUMES_ROOT"))
	if customVolumesRoot != "" && filepath.IsAbs(customVolumesRoot) {
		candidates = append(candidates, filepath.Join(filepath.Clean(customVolumesRoot), volume, "_data"))
	} else if strings.HasSuffix(mount, "/"+volume+"/_data") {
		defaultCandidate := filepath.Join(defaultLocalVolumesRoot, volume, "_data")
		if defaultCandidate != mount {
			candidates = append(candidates, defaultCandidate)
		}
	}
	if hostRoot := localVolumeHostRoot(t.endpoint); hostRoot != "" && filepath.IsAbs(hostRoot) {
		hostCandidate := filepath.Join(filepath.Clean(hostRoot), mount)
		if hostCandidate != mount {
			candidates = append(candidates, hostCandidate)
		}
	}

	var resolved string
	var lastErr error
	for _, candidate := range candidates {
		if err := volumebrowser.OpenRoot(candidate); err == nil {
			resolved = candidate
			break
		} else {
			lastErr = err
		}
	}
	if resolved == "" {
		if errors.Is(lastErr, syscall.ENOSYS) || errors.Is(lastErr, syscall.EOPNOTSUPP) {
			resp, respErr := textError(http.StatusNotImplemented, "The host kernel or filesystem does not support safe volume browsing")
			return "", resp, respErr
		}
		resp, respErr := textError(http.StatusNotFound, "Docker volume is not mounted inside Portainer. Mount the Docker volumes directory (e.g. /var/lib/docker/volumes:/var/lib/docker/volumes) into Portainer to browse local volumes")
		return "", resp, respErr
	}

	if err := t.checkLocalPortainerInternalDir(r, resolved, info.Options); err != nil {
		resp, respErr := utils.WriteAccessDeniedResponse()
		return "", resp, respErr
	}

	return resolved, nil, nil
}

func localPathsOverlap(a, b string) bool {
	a = filepath.Clean(a)
	b = filepath.Clean(b)
	if a == "" || b == "" {
		return false
	}
	if a == b || a == "/" || b == "/" {
		return true
	}
	sep := string(os.PathSeparator)
	return strings.HasPrefix(a, b+sep) || strings.HasPrefix(b, a+sep)
}

func pathMatchesProtected(candidate string, protected []string) bool {
	candClean := filepath.Clean(candidate)
	if candClean == "" {
		return false
	}
	candPaths := []string{candClean}
	if eval, err := filepath.EvalSymlinks(candClean); err == nil && eval != "" && eval != candClean {
		candPaths = append(candPaths, filepath.Clean(eval))
	}
	candInfo, candErr := os.Stat(candClean)

	for _, dir := range protected {
		dirClean := filepath.Clean(dir)
		if dirClean == "" || dirClean == "/" {
			continue
		}
		dirPaths := []string{dirClean}
		if eval, err := filepath.EvalSymlinks(dirClean); err == nil && eval != "" && eval != dirClean {
			dirPaths = append(dirPaths, filepath.Clean(eval))
		}
		for _, cp := range candPaths {
			for _, dp := range dirPaths {
				if localPathsOverlap(cp, dp) {
					return true
				}
			}
		}
		if candErr == nil {
			if info, err := os.Stat(dirClean); err == nil && os.SameFile(candInfo, info) {
				return true
			}
		}
	}
	return false
}

// checkLocalPortainerInternalDir prevents non-global-admin callers (such as
// scoped environment admins) from browsing Portainer's own data directory,
// stack-configuration revision root, or a bind-backed volume targeting their
// parent directories (or Docker runtime storage) on the same host.
func (t *Transport) checkLocalPortainerInternalDir(r *http.Request, root string, opts map[string]string) error {
	tokenData, err := security.RetrieveTokenData(r)
	if err != nil {
		return err
	}
	if tokenData.Role == portainer.AdministratorRole {
		return nil
	}

	var protected []string
	if t.dataStore != nil && t.dataStore.Connection() != nil {
		if p := strings.TrimSpace(t.dataStore.Connection().GetStorePath()); p != "" {
			protected = append(protected, p)
		}
	}
	protected = append(protected, "/data")
	if p := strings.TrimSpace(os.Getenv("PORTAINER_STACK_CONFIG_ROOT")); p != "" {
		protected = append(protected, p)
	}

	if pathMatchesProtected(root, protected) {
		return errors.New("protected portainer storage")
	}

	if device := strings.TrimSpace(opts["device"]); strings.HasPrefix(device, "/") && !strings.HasPrefix(device, "//") {
		deviceProtected := append([]string(nil), protected...)
		deviceProtected = append(deviceProtected, "/var/lib/docker", "/var/run/docker.sock", "/run/docker.sock")
		if p := strings.TrimSpace(os.Getenv("PORTAINER_LOCAL_VOLUMES_ROOT")); p != "" {
			deviceProtected = append(deviceProtected, p)
		}
		if pathMatchesProtected(device, deviceProtected) {
			return errors.New("protected portainer bind device")
		}
		if hostRoot := localVolumeHostRoot(t.endpoint); hostRoot != "" && filepath.IsAbs(hostRoot) {
			hostDevice := filepath.Join(filepath.Clean(hostRoot), filepath.Clean(device))
			if eval, err := filepath.EvalSymlinks(hostDevice); err == nil {
				if stripped, ok := strings.CutPrefix(eval, filepath.Clean(hostRoot)); ok && stripped != "" {
					if pathMatchesProtected(stripped, deviceProtected) {
						return errors.New("protected portainer bind device")
					}
				}
			}
		}
	}
	return nil
}

func (t *Transport) handleLocalVolumeBrowse(r *http.Request) (*http.Response, error) {
	if r.Header.Get("Upgrade") != "" {
		return textError(http.StatusBadRequest, "WebSocket upgrades are not supported for volume browsing")
	}
	unversioned := httprequest.TrimDockerVersion(r.URL.Path)
	action := strings.TrimPrefix(unversioned, "/v2/browse/")

	q := r.URL.Query()
	volumes := q["volumeID"]
	if len(volumes) != 1 || volumes[0] == "" {
		return textError(http.StatusBadRequest, "Host browsing requires a Portainer Agent")
	}
	volume := volumes[0]
	if !volumebrowser.ValidVolume(volume) {
		return textError(http.StatusBadRequest, "Invalid volume name")
	}

	switch action {
	case "ls":
		return t.handleLocalVolumeList(r, volume)
	case "get":
		return t.handleLocalVolumeGet(r, volume)
	case "put":
		return t.handleLocalVolumePut(r, volume)
	case "mkdir":
		return t.handleLocalVolumeMkdir(r, volume)
	case "rename":
		return t.handleLocalVolumeRename(r, volume)
	case "delete":
		return t.handleLocalVolumeDelete(r, volume)
	default:
		return textError(http.StatusNotFound, "Unsupported volume browse action")
	}
}

func (t *Transport) handleLocalVolumeList(r *http.Request, volume string) (*http.Response, error) {
	if r.Method != http.MethodGet {
		return textError(http.StatusMethodNotAllowed, "Use GET to list volume files")
	}
	q := r.URL.Query()
	if len(q["path"]) > 1 {
		return textError(http.StatusBadRequest, "Invalid path parameter")
	}
	dirPath := q.Get("path")
	if dirPath == "" {
		dirPath = "/"
	}
	if _, err := volumebrowser.ParseExistingPath(dirPath, true); err != nil {
		return textError(http.StatusBadRequest, "Invalid directory path")
	}
	root, failure, err := t.resolveLocalVolumeRoot(r, volume)
	if err != nil || failure != nil {
		return failure, err
	}
	entries, err := volumebrowser.ListDirectory(root, dirPath)
	if err != nil {
		return localVolumeErrorResponse(err, false)
	}
	return textResponse(http.StatusOK, entries)
}

func (t *Transport) handleLocalVolumeGet(r *http.Request, volume string) (*http.Response, error) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return textError(http.StatusMethodNotAllowed, "Use GET to download a volume file")
	}
	q := r.URL.Query()
	if len(q["path"]) != 1 || q.Get("path") == "" {
		return textError(http.StatusBadRequest, "Invalid file path")
	}
	filePath := q.Get("path")
	if _, err := volumebrowser.ParseExistingPath(filePath, false); err != nil {
		return textError(http.StatusBadRequest, "Invalid file path")
	}
	root, failure, err := t.resolveLocalVolumeRoot(r, volume)
	if err != nil || failure != nil {
		return failure, err
	}
	opened, err := volumebrowser.OpenFile(root, filePath)
	if err != nil {
		return localVolumeErrorResponse(err, false)
	}

	headers := http.Header{
		"Content-Type":           []string{"application/octet-stream"},
		"Content-Disposition":    []string{contentDispositionAttachment(opened.Name)},
		"Accept-Ranges":          []string{"bytes"},
		"Cache-Control":          []string{"no-store"},
		"X-Content-Type-Options": []string{"nosniff"},
	}

	if rangeHeader := r.Header.Get("Range"); rangeHeader != "" {
		start, end, ok, unsatisfiable := parseSingleByteRange(rangeHeader, opened.Size)
		if unsatisfiable {
			_ = opened.File.Close()
			headers.Set("Content-Range", fmt.Sprintf("bytes */%d", opened.Size))
			return &http.Response{
				StatusCode:    http.StatusRequestedRangeNotSatisfiable,
				Header:        headers,
				Body:          http.NoBody,
				ContentLength: 0,
			}, nil
		}
		if ok {
			length := end - start + 1
			headers.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, opened.Size))
			headers.Set("Content-Length", strconv.FormatInt(length, 10))
			if r.Method == http.MethodHead {
				_ = opened.File.Close()
				return &http.Response{
					StatusCode:    http.StatusPartialContent,
					Header:        headers,
					Body:          http.NoBody,
					ContentLength: length,
				}, nil
			}
			if _, seekErr := opened.File.Seek(start, io.SeekStart); seekErr != nil {
				_ = opened.File.Close()
				return localVolumeErrorResponse(seekErr, false)
			}
			return &http.Response{
				StatusCode:    http.StatusPartialContent,
				Header:        headers,
				Body:          &limitedFileReadCloser{r: io.LimitReader(opened.File, length), f: opened.File},
				ContentLength: length,
			}, nil
		}
	}

	headers.Set("Content-Length", strconv.FormatInt(opened.Size, 10))
	if r.Method == http.MethodHead {
		_ = opened.File.Close()
		return &http.Response{
			StatusCode:    http.StatusOK,
			Header:        headers,
			Body:          http.NoBody,
			ContentLength: opened.Size,
		}, nil
	}
	return &http.Response{
		StatusCode:    http.StatusOK,
		Header:        headers,
		Body:          opened.File,
		ContentLength: opened.Size,
	}, nil
}

type limitedFileReadCloser struct {
	r io.Reader
	f *os.File
}

func (l *limitedFileReadCloser) Read(p []byte) (int, error) { return l.r.Read(p) }
func (l *limitedFileReadCloser) Close() error               { return l.f.Close() }

func parseSingleByteRange(header string, size int64) (start, end int64, ok, unsatisfiable bool) {
	spec, hasPrefix := strings.CutPrefix(strings.TrimSpace(header), "bytes=")
	if !hasPrefix || spec == "" || strings.Contains(spec, ",") {
		return 0, 0, false, false
	}
	rawStart, rawEnd, hasDash := strings.Cut(strings.TrimSpace(spec), "-")
	if !hasDash {
		return 0, 0, false, false
	}
	rawStart = strings.TrimSpace(rawStart)
	rawEnd = strings.TrimSpace(rawEnd)

	if rawStart == "" {
		suffix, err := strconv.ParseInt(rawEnd, 10, 64)
		if err != nil || suffix <= 0 {
			return 0, 0, false, false
		}
		if size == 0 {
			return 0, 0, false, true
		}
		if suffix >= size {
			return 0, size - 1, true, false
		}
		return size - suffix, size - 1, true, false
	}

	s, err := strconv.ParseInt(rawStart, 10, 64)
	if err != nil || s < 0 {
		return 0, 0, false, false
	}
	if rawEnd == "" {
		if size == 0 || s >= size {
			return 0, 0, false, true
		}
		return s, size - 1, true, false
	}
	e, err := strconv.ParseInt(rawEnd, 10, 64)
	if err != nil || e < s {
		return 0, 0, false, false
	}
	if size == 0 || s >= size {
		return 0, 0, false, true
	}
	if e >= size {
		e = size - 1
	}
	return s, e, true, false
}

func (t *Transport) handleLocalVolumePut(r *http.Request, volume string) (*http.Response, error) {
	if r.Method != http.MethodPost {
		return textError(http.StatusMethodNotAllowed, "Use POST to upload a volume file")
	}
	root, failure, err := t.resolveLocalVolumeRoot(r, volume)
	if err != nil || failure != nil {
		return failure, err
	}
	mr, err := r.MultipartReader()
	if err != nil {
		return textError(http.StatusBadRequest, "Invalid file upload")
	}

	var (
		parent  string
		hasPath bool
		hasFile bool
	)
	limit := maxLocalVolumeUploadBytes()

	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return textError(http.StatusBadRequest, "Invalid file upload")
		}

		switch part.FormName() {
		case "Path":
			if hasPath || hasFile {
				_ = part.Close()
				return textError(http.StatusBadRequest, "Provide a destination and one file per request")
			}
			raw, readErr := io.ReadAll(io.LimitReader(part, maxLocalUploadPathFieldBytes+1))
			_ = part.Close()
			if readErr != nil || int64(len(raw)) > maxLocalUploadPathFieldBytes {
				return textError(http.StatusBadRequest, "Invalid upload path or filename")
			}
			parent = string(raw)
			hasPath = true

		case "file":
			if hasFile || !hasPath {
				_ = part.Close()
				return textError(http.StatusBadRequest, "Provide a destination and one file per request")
			}
			filename := part.FileName()
			_, params, parseErr := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
			if parseErr != nil || params["filename"] != filename || volumebrowser.ValidateFile(parent, filename) != nil {
				_ = part.Close()
				return textError(http.StatusBadRequest, "Invalid upload path or filename")
			}
			writeErr := volumebrowser.WriteFile(root, parent, filename, &localLimitedUploadReader{r: part, remaining: limit})
			_ = part.Close()
			if writeErr != nil {
				if errors.Is(writeErr, errLocalUploadTooLarge) {
					return textError(http.StatusRequestEntityTooLarge, "Uploaded file exceeds maximum allowed size")
				}
				return localVolumeErrorResponse(writeErr, true)
			}
			hasFile = true

		default:
			_ = part.Close()
			return textError(http.StatusBadRequest, "Provide a destination and one file per request")
		}
	}

	if !hasPath || !hasFile {
		return textError(http.StatusBadRequest, "Provide a destination and one file per request")
	}
	return noContentResponse(), nil
}

func (t *Transport) handleLocalVolumeMkdir(r *http.Request, volume string) (*http.Response, error) {
	if r.Method != http.MethodPost {
		return textError(http.StatusMethodNotAllowed, "Use POST to create a volume directory")
	}
	d, err := volumebrowser.ParseDirectoryRequest(r.URL.RawQuery)
	if err != nil || d.Volume != volume {
		return textError(http.StatusBadRequest, "Provide a volume, an existing parent and a relative directory path")
	}
	root, failure, err := t.resolveLocalVolumeRoot(r, volume)
	if err != nil || failure != nil {
		return failure, err
	}
	if err := volumebrowser.CreateDirectory(root, d.Parent, d.Path); err != nil {
		return localVolumeErrorResponse(err, true)
	}
	return noContentResponse(), nil
}

func (t *Transport) handleLocalVolumeRename(r *http.Request, volume string) (*http.Response, error) {
	if r.Method != http.MethodPut {
		return textError(http.StatusMethodNotAllowed, "Use PUT to rename a volume entry")
	}
	if r.Body == nil {
		return textError(http.StatusBadRequest, "CurrentFilePath and NewFilePath are required")
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, maxLocalRenamePayloadBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxLocalRenamePayloadBytes {
		return textError(http.StatusBadRequest, "Invalid rename payload")
	}
	var payload struct {
		CurrentFilePath string `json:"CurrentFilePath"`
		NewFilePath     string `json:"NewFilePath"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&payload); err != nil || dec.Decode(new(any)) != io.EOF {
		return textError(http.StatusBadRequest, "CurrentFilePath and NewFilePath are required")
	}
	if _, err := volumebrowser.ParseExistingPath(payload.CurrentFilePath, false); err != nil {
		return textError(http.StatusBadRequest, "Invalid source path")
	}
	if _, err := volumebrowser.ParseNewPath(payload.NewFilePath); err != nil {
		return textError(http.StatusBadRequest, "Invalid destination path")
	}
	root, failure, err := t.resolveLocalVolumeRoot(r, volume)
	if err != nil || failure != nil {
		return failure, err
	}
	if err := volumebrowser.Rename(root, payload.CurrentFilePath, payload.NewFilePath); err != nil {
		return localVolumeErrorResponse(err, true)
	}
	return noContentResponse(), nil
}

func (t *Transport) handleLocalVolumeDelete(r *http.Request, volume string) (*http.Response, error) {
	if r.Method != http.MethodDelete {
		return textError(http.StatusMethodNotAllowed, "Use DELETE to remove a volume entry")
	}
	q := r.URL.Query()
	if len(q["path"]) != 1 || q.Get("path") == "" {
		return textError(http.StatusBadRequest, "Invalid path")
	}
	target := q.Get("path")
	if _, err := volumebrowser.ParseExistingPath(target, false); err != nil {
		return textError(http.StatusBadRequest, "Invalid path")
	}
	root, failure, err := t.resolveLocalVolumeRoot(r, volume)
	if err != nil || failure != nil {
		return failure, err
	}
	if err := volumebrowser.Delete(root, target); err != nil {
		return localVolumeErrorResponse(err, true)
	}
	return noContentResponse(), nil
}

func (t *Transport) writeLocalVolumeText(r *http.Request, volume, filePath, content string) (*http.Response, error) {
	root, failure, err := t.resolveLocalVolumeRoot(r, volume)
	if err != nil || failure != nil {
		return failure, err
	}
	if err := volumebrowser.ReplaceExistingFile(root, filePath, strings.NewReader(content)); err != nil {
		return localVolumeErrorResponse(err, true)
	}
	return nil, nil
}

func contentDispositionAttachment(filename string) string {
	if filename == "" {
		return "attachment"
	}
	if disposition := mime.FormatMediaType("attachment", map[string]string{"filename": filename}); disposition != "" {
		return disposition
	}
	return "attachment"
}

func noContentResponse() *http.Response {
	return &http.Response{
		StatusCode: http.StatusNoContent,
		Header: http.Header{
			"Cache-Control": []string{"no-store"},
		},
		Body:          http.NoBody,
		ContentLength: 0,
	}
}

func localVolumeErrorResponse(err error, writeOp bool) (*http.Response, error) {
	switch {
	case errors.Is(err, syscall.ENOENT):
		return textError(http.StatusNotFound, "Volume mount or path not found. Refresh the directory and try again")
	case errors.Is(err, syscall.EACCES), errors.Is(err, syscall.EPERM), errors.Is(err, syscall.EROFS):
		if writeOp {
			return textError(http.StatusForbidden, "Local Portainer cannot write to this volume. Mount the Docker volumes directory (e.g. /var/lib/docker/volumes:/var/lib/docker/volumes) read-write into Portainer and check directory permissions")
		}
		return textError(http.StatusForbidden, "Local Portainer cannot read this path. Check the volume mount and directory permissions")
	case errors.Is(err, syscall.ENOSYS), errors.Is(err, syscall.EOPNOTSUPP):
		return textError(http.StatusNotImplemented, "The host kernel or filesystem does not support safe volume browsing")
	case errors.Is(err, syscall.ELOOP), errors.Is(err, syscall.EXDEV), errors.Is(err, syscall.ENOTDIR), errors.Is(err, syscall.EISDIR), errors.Is(err, syscall.EEXIST), errors.Is(err, syscall.EBUSY):
		return textError(http.StatusConflict, "A path component conflicts with a file, directory, link, or nested mount")
	case errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
		return textError(http.StatusInsufficientStorage, "The volume has insufficient free space")
	case errors.Is(err, volumebrowser.ErrInvalidPath), errors.Is(err, syscall.EINVAL):
		return textError(http.StatusBadRequest, "Invalid volume or path")
	default:
		if writeOp {
			return textError(http.StatusInternalServerError, "Unable to write to the volume")
		}
		return textError(http.StatusInternalServerError, "Unable to browse the volume")
	}
}
