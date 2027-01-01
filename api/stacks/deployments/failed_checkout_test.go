package deployments

import (
	"errors"
	"os"
	"testing"

	"github.com/portainer/portainer/pkg/libstack"

	"github.com/stretchr/testify/require"
)

func TestInstallAutomaticKeepsAMountedCheckout(t *testing.T) {
	failed := errors.New("up failed")
	root := t.TempDir()
	project, stage := root+"/1", root+"/.automatic-x"
	checkout, kept := stage+"/checkout", project+".failed-.automatic-x"
	writeTree(t, project, map[string]string{"app.conf": "old"})

	deploy := func(mounted bool, err error) error {
		require.NoError(t, os.RemoveAll(stage))
		writeTree(t, checkout, map[string]string{"app.conf": "new"})
		folder := &libstack.ReplacedFolder{Path: project}
		return installAutomatic(folder, checkout, nil, func() error {
			folder.Mounted = mounted
			return err
		})
	}

	// Nothing was created from the checkout, so it goes away with the staging directory.
	require.ErrorIs(t, deploy(false, failed), failed)
	require.NoDirExists(t, kept)
	requireFile(t, project, "app.conf", "old")

	require.ErrorIs(t, deploy(true, failed), failed)
	requireFile(t, kept, "app.conf", "new")
	requireFile(t, project, "app.conf", "old")

	// A retry that fails part way leaves some containers on the earlier one.
	earlier := project + ".failed-.automatic-old"
	require.NoError(t, os.Rename(kept, earlier))
	require.ErrorIs(t, deploy(true, failed), failed)
	requireFile(t, earlier, "app.conf", "new")
	requireFile(t, kept, "app.conf", "new")

	require.NoError(t, deploy(true, nil))
	require.NoDirExists(t, earlier)
	require.NoDirExists(t, kept)
	requireFile(t, project, "app.conf", "new")
}
