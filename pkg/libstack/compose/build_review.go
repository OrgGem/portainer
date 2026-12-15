package compose

import (
	"fmt"
	"path/filepath"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/portainer/portainer/pkg/libstack"
)

// Compare the resolved Compose model with the literal Git preview before any
// build. A prebuilt service must never silently become a Dockerfile build.
func validateReviewedBuilds(project *types.Project, root string, review *libstack.BuildReview) error {
	if review == nil {
		return nil
	}
	if root == "" {
		root = project.WorkingDir
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	seen := 0
	for name, svc := range project.Services {
		b := svc.Build
		if b == nil {
			continue
		}
		expected, ok := review.Sources[name]
		if !ok || b.DockerfileInline != "" || len(b.AdditionalContexts) != 0 || len(b.SSH) != 0 || len(b.Secrets) != 0 || len(b.CacheFrom) != 0 || len(b.CacheTo) != 0 {
			return fmt.Errorf("unreviewed build inputs for service %s", name)
		}
		ctxPath := b.Context
		if !filepath.IsAbs(ctxPath) {
			ctxPath = filepath.Join(absRoot, ctxPath) //nolint:forbidigo // mirror Docker's path resolution before comparing
		}
		file := b.Dockerfile
		if file == "" {
			file = "Dockerfile"
		}
		if !filepath.IsAbs(file) {
			file = filepath.Join(ctxPath, file) //nolint:forbidigo // mirror Docker's path resolution before comparing
		}
		ctx, ctxErr := filepath.Rel(absRoot, ctxPath)
		rel, fileErr := filepath.Rel(absRoot, file)
		if ctxErr != nil || fileErr != nil || filepath.ToSlash(ctx) != expected.Context || filepath.ToSlash(rel) != expected.Dockerfile {
			return fmt.Errorf("build source changed for service %s", name)
		}
		seen++
	}
	if seen != len(review.Sources) {
		return fmt.Errorf("reviewed build service missing from Compose project")
	}
	return nil
}
