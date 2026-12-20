package git

import (
	"context"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/filesystem"
	gittypes "github.com/portainer/portainer/api/git/types"

	"github.com/pkg/errors"
	"github.com/rs/zerolog/log"
)

var (
	ErrInvalidGitCredential = errors.New("Invalid git credential")
)

type CloneOptions struct {
	ProjectPath   string
	URL           string
	ReferenceName string
	Username      string
	Password      string
	// TLSSkipVerify skips SSL verification when cloning the Git repository
	TLSSkipVerify bool `example:"false"`
}

func CloneWithBackup(ctx context.Context, gitService portainer.GitService, fileService portainer.FileService, options CloneOptions) (clean func(), err error) {
	commit, _, err := CloneWithRestorableBackup(ctx, gitService, fileService, options)
	return commit, err
}

// CloneWithRestorableBackup moves ProjectPath to "<ProjectPath>-old" and clones
// into ProjectPath. Callers should defer rollback() after a nil error and call
// commit() only once DB persistence and deployment handoff succeed. Calling
// rollback() before commit() restores "<ProjectPath>-old" back to ProjectPath;
// calling commit() removes "<ProjectPath>-old" and makes rollback() a no-op.
func CloneWithRestorableBackup(ctx context.Context, gitService portainer.GitService, fileService portainer.FileService, options CloneOptions) (commit func(), rollback func(), err error) {
	backupProjectPath := options.ProjectPath + "-old"
	active := false

	commit = func() {
		if !active {
			return
		}
		active = false

		if err := fileService.RemoveDirectory(backupProjectPath); err != nil {
			log.Warn().Err(err).Msg("unable to remove git repository directory")
		}
	}

	rollback = func() {
		if !active {
			return
		}
		active = false

		if err := filesystem.MoveDirectory(backupProjectPath, options.ProjectPath, true); err != nil {
			log.Warn().Err(err).Msg("failed restoring backup folder")
		}
	}

	if err := filesystem.MoveDirectory(options.ProjectPath, backupProjectPath, true); err != nil {
		return commit, rollback, errors.WithMessage(err, "Unable to move git repository directory")
	}

	active = true

	if err := gitService.CloneRepository(
		ctx,
		options.ProjectPath,
		options.URL,
		options.ReferenceName,
		options.Username,
		options.Password,
		options.TLSSkipVerify,
	); err != nil {
		rollback()

		if errors.Is(err, gittypes.ErrAuthenticationFailure) {
			return commit, rollback, errors.WithMessage(err, ErrInvalidGitCredential.Error())
		}

		return commit, rollback, errors.WithMessage(err, "Unable to clone git repository")
	}

	return commit, rollback, nil
}
