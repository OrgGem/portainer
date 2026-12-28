// Package buildtrace passes a per-operation progress observer to the shared
// build code without linking server-side audit storage into the Agent.
package buildtrace

import "context"

type key struct{}
type Observer func(ctx context.Context, action, result, reason string)

func WithObserver(ctx context.Context, fn Observer) context.Context {
	return context.WithValue(ctx, key{}, fn)
}

func Stage(ctx context.Context, action, result, reason string) {
	if fn, _ := ctx.Value(key{}).(Observer); fn != nil {
		fn(ctx, action, result, reason)
	}
}
