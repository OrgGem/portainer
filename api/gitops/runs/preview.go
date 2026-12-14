package runs

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/distribution/reference"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/filesystem"
	gittypes "github.com/portainer/portainer/api/git/types"
	"github.com/portainer/portainer/pkg/libstack"
	"github.com/segmentio/encoding/json"
	"go.yaml.in/yaml/v3"
)

type Change struct{ Path, Action string }
type ServiceChange struct {
	Name, Action, Before, After string
	Build                       *libstack.BuildSource `json:",omitempty"`
}
type Preview struct {
	ID, Commit  string
	EndorsedBy  string
	CanFinalize bool
	Promotion   *Promotion
	CI          *BuildInfo
	Expires     int64
	Files       []Change
	Total       int
	Services    []ServiceChange
	Warnings    []string
	Blocked     string
}

func Fingerprint(stack *portainer.Stack, cfg *gittypes.RepoConfig, id portainer.SourceID) (string, error) {
	data, err := json.Marshal([]any{stack, cfg, id})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

func ValidPaths(paths []string) bool {
	if len(paths) > 32 {
		return false
	}
	for _, p := range paths {
		if !fs.ValidPath(p) || len(p) > 512 || strings.ContainsAny(p, "\\\x00") {
			return false
		}
	}
	return true
}

func manifest(root string) (map[string]string, error) {
	files := map[string]string{}
	err := filepath.WalkDir(root, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() || len(files) >= 25000 {
			return errors.New("unsupported repository file or size")
		}
		rel, err := filepath.Rel(root, name)
		if err != nil {
			return err
		}
		f, err := os.Open(name)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		h := sha256.New()
		if _, err = io.Copy(h, f); err != nil {
			return err
		}
		info, err := f.Stat()
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = fmt.Sprintf("%o:%x", info.Mode().Perm()&0111, h.Sum(nil))
		return nil
	})
	return files, err
}

type composeFile struct {
	Services                            map[string]map[string]any
	Volumes, Networks, Configs, Secrets map[string]any
	Include                             any
	CI                                  any `yaml:"x-portainer-ci"`
}

func parseFile(root, name string) (composeFile, error) {
	var c composeFile
	f, err := os.OpenInRoot(root, name)
	if err != nil {
		return c, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 4<<20 {
		return c, errors.New("invalid compose file")
	}
	dec := yaml.NewDecoder(f)
	if err := dec.Decode(&c); err != nil {
		return c, err
	}
	if !errors.Is(dec.Decode(new(any)), io.EOF) || len(c.Services) == 0 {
		return c, errors.New("expected a single Compose document")
	}
	return c, nil
}

// Validate Docker syntax but keep the exact Compose spelling for CI signatures
// and for comparison with the running container's Config.Image.
func validImageReference(image string) bool {
	_, err := reference.ParseNormalizedNamed(image)
	return err == nil
}

func imageName(service map[string]any) string {
	image, _ := service["image"].(string)
	if !validImageReference(image) {
		return ""
	}
	return image
}

// BuildInfo is display-only until verifyBuild authenticates the signed inputs.
// Verified and Release are computed locally, never copied from Compose.
type BuildInfo struct {
	Repository string
	Commit     string
	Run        string
	Workflow   string `json:",omitempty"`
	Verified   bool
	Release    string `json:",omitempty"`
}

var (
	githubRepository = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]{0,38}/[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,99}$`)
	gitSHA           = regexp.MustCompile(`^[a-f0-9]{40}$`)
	runID            = regexp.MustCompile(`^[1-9][0-9]{0,18}$`)
)

func buildInfo(value any) *BuildInfo {
	fields, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	repo, _ := fields["repository"].(string)
	commit, _ := fields["commit"].(string)
	run, _ := fields["run"].(string)
	if !githubRepository.MatchString(repo) || !gitSHA.MatchString(commit) || !runID.MatchString(run) {
		return nil
	}
	return &BuildInfo{Repository: repo, Commit: commit, Run: run}
}

func (p *Preview) inspect(old, next composeFile, root, entry string) {
	p.CI = buildInfo(next.CI)
	if next.CI != nil && p.CI == nil {
		p.Warnings = append(p.Warnings, "Invalid CI metadata ignored.")
	}
	if len(next.Services) == 0 {
		p.Blocked = "Compose must contain at least one service."
	}
	if next.Include != nil {
		p.Blocked = "Compose includes are not supported for approval."
	}
	if !reflect.DeepEqual(old.Volumes, next.Volumes) || !reflect.DeepEqual(old.Networks, next.Networks) {
		p.Warnings = append(p.Warnings, "Volume or network definitions changed. Check persistent data and connectivity.")
	}
	names := map[string]bool{}
	for name := range old.Services {
		names[name] = true
	}
	nextNames := make([]string, 0, len(next.Services))
	for name := range next.Services {
		names[name] = true
		nextNames = append(nextNames, name)
	}
	slices.Sort(nextNames)
	mutable := false
	builds := make(map[string]*libstack.BuildSource)
	for _, name := range nextNames {
		svc := next.Services[name]
		if svc["deploy"] != nil || svc["scale"] != nil {
			p.Blocked = "Review requires one container per service. Deployment and scale overrides are unsupported."
		}
		image := imageName(svc)
		if svc["extends"] != nil || svc["profiles"] != nil || svc["provider"] != nil {
			p.Blocked = "Extends, profiles and providers require separate review."
		} else if svc["build"] != nil {
			if source := buildSource(root, entry, svc["build"]); source == nil {
				p.Blocked = "Service " + name + " requires an existing Dockerfile and a single build context in this Git checkout. Use literal relative paths without external build inputs."
			} else if svc["image"] != nil && (image == "" || strings.Contains(image, "@")) {
				p.Blocked = "Use a valid output image name or tag without a digest for " + name + ", or omit image."
			} else {
				builds[name] = source
			}
		} else if image == "" {
			p.Blocked = "Provide a valid image reference or Dockerfile build for " + name + "."
		} else if !strings.Contains(image, "@") {
			mutable = true
		}
		if !reflect.DeepEqual(old.Services[name]["volumes"], svc["volumes"]) || !reflect.DeepEqual(old.Services[name]["networks"], svc["networks"]) {
			p.Warnings = append(p.Warnings, "Check mounts and networks for "+name+".")
		}
	}
	if mutable {
		p.Warnings = append(p.Warnings, "Image tags are mutable. A tag can point to different content between review, deployment and promotion. CI signatures cover the image reference.")
	}
	if len(builds) > 0 {
		p.Warnings = append(p.Warnings, "Approval will build services on the target Docker host from this checkout. Review Dockerfiles, build arguments and base images before approving.")
	}
	allNames := make([]string, 0, len(names))
	for name := range names {
		allNames = append(allNames, name)
	}
	slices.Sort(allNames)
	for _, name := range allNames {
		a, b := old.Services[name], next.Services[name]
		action := "changed"
		switch {
		case b == nil:
			action = "removed"
			p.Warnings = append(p.Warnings, "Removed service "+name+". Check volumes and orphan removal settings.")
		case a == nil:
			action = "added"
		case reflect.DeepEqual(a, b):
			action = "unchanged"
		}
		p.Services = append(p.Services, ServiceChange{Name: name, Action: action, Before: imageName(a), After: imageName(b), Build: builds[name]})
	}
}

// A path filter is an optimization. Never infer an unchanged stack when
// an input may be resolved from a shared path outside the filter.
func needsFullTree(c composeFile) bool {
	if c.Include != nil || len(c.Configs)+len(c.Secrets)+len(c.Volumes) > 0 {
		return true
	}
	for _, svc := range c.Services {
		for _, k := range []string{"build", "extends", "volumes", "env_file", "label_file", "configs", "secrets", "develop", "models"} {
			if svc[k] != nil {
				return true
			}
		}
	}
	return false
}

// Outcome is shared by interactive reviews and automatic detection.
// A failed stack can retry the same tree after its environment is repaired.
func (p Preview) Outcome(s *portainer.Stack) (string, string) {
	if p.Blocked != "" {
		return "blocked", p.Blocked
	}
	if p.Total == 0 && s.Status != portainer.StackStatusError {
		return "skipped", "No changes in watched paths"
	}
	return "detected", "Changes ready for review"
}

func Compare(s *portainer.Stack, dir, sha string) (Preview, error) {
	p := Preview{Commit: sha}
	after, err := manifest(dir)
	if err != nil {
		return p, err
	}
	before, err := manifest(s.ProjectPath)
	if err != nil {
		return p, err
	}
	// Portainer writes stack.env into ProjectPath when stack.Env is set.
	// Exclude that generated runtime file unless the Git tree tracks stack.env.
	if len(s.Env) > 0 {
		if _, tracked := after["stack.env"]; !tracked {
			delete(before, "stack.env")
		}
	}
	old, oldErr := parseFile(s.ProjectPath, s.EntryPoint)
	next, err := parseFile(dir, s.EntryPoint)
	if err != nil {
		p.Blocked = "Unable to read a single Compose document at the stack entry point."
	} else {
		p.inspect(old, next, dir, s.EntryPoint)
		if policy := s.GitReviewPolicy; policy != nil && policy.PublicKey != "" && p.Blocked == "" {
			p.verifyBuild(*policy, next.CI)
		}
	}
	if oldErr != nil {
		p.Warnings = append(p.Warnings, "Previous Compose file unavailable. Treat all services as new.")
	}
	if len(s.AdditionalFiles) > 0 {
		p.Blocked = "Multiple Compose files require a merged review. Approval is unavailable."
	}
	full := len(s.GitWatchPaths) == 0 || oldErr != nil || err != nil || needsFullTree(old) || needsFullTree(next) || len(s.AdditionalFiles) > 0
	if full && len(s.GitWatchPaths) > 0 {
		p.Warnings = append(p.Warnings, "Shared or unresolved inputs. Checking the entire repository.")
	}
	entry := path.Clean(filepath.ToSlash(s.EntryPoint))
	entryEnv := path.Clean(filepath.ToSlash(filesystem.JoinPaths(path.Dir(entry), ".env")))
	additional := make([]string, 0, len(s.AdditionalFiles))
	for _, f := range s.AdditionalFiles {
		additional = append(additional, path.Clean(filepath.ToSlash(f)))
	}
	add := func(name, action string) {
		match := full || name == entry || name == ".env" || name == entryEnv || slices.Contains(additional, name)
		for _, prefix := range s.GitWatchPaths {
			if prefix == "." || name == prefix || strings.HasPrefix(name, prefix+"/") {
				match = true
			}
		}
		if match {
			p.Files = append(p.Files, Change{name, action})
		}
	}
	for name, v := range after {
		if prior, ok := before[name]; !ok {
			add(name, "added")
		} else if prior != v {
			add(name, "modified")
		}
	}
	for name := range before {
		if _, ok := after[name]; !ok {
			add(name, "deleted")
		}
	}
	slices.SortFunc(p.Files, func(a, b Change) int { return strings.Compare(a.Path, b.Path) })
	p.Total = len(p.Files)
	if p.Total > 100 {
		p.Files = p.Files[:100]
	}
	return p, nil
}
