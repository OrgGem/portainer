package libstack

import "context"

// ReplacedFolder tells a Compose deployment that the stack folder is a new
// directory at the same path. A container keeps the directory it was created
// with, so the services that mount something in Path have to be recreated.
type ReplacedFolder struct {
	Path string
	// Mounted is set once containers may have been created from the new directory.
	Mounted bool
}

type replacedFolderKey struct{}

func WithReplacedFolder(ctx context.Context, folder *ReplacedFolder) context.Context {
	return context.WithValue(ctx, replacedFolderKey{}, folder)
}

func ReplacedFolderFromContext(ctx context.Context) *ReplacedFolder {
	folder, _ := ctx.Value(replacedFolderKey{}).(*ReplacedFolder)
	return folder
}
