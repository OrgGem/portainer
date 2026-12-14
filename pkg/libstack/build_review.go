package libstack

import "context"

// BuildSource paths are relative to the root of the reviewed Git checkout.
type BuildSource struct {
	Context    string
	Dockerfile string
}

// BuildReview belongs to one synchronous Compose deployment. The caller supplies
// the approved sources. Compose records the IDs of the images it actually built
// before starting containers, so verification never needs to resolve a tag.
type BuildReview struct {
	Sources  map[string]BuildSource
	ImageIDs map[string]string
}

type buildReviewKey struct{}

func WithBuildReview(ctx context.Context, review *BuildReview) context.Context {
	return context.WithValue(ctx, buildReviewKey{}, review)
}

func BuildReviewFromContext(ctx context.Context) *BuildReview {
	review, _ := ctx.Value(buildReviewKey{}).(*BuildReview)
	return review
}
