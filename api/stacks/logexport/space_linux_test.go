package logexport

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCollectorFilesystemQuota(t *testing.T) {
	free, err := availableSpace(int32(4096), 100, 10, 409600)
	require.NoError(t, err)
	require.EqualValues(t, 40960, free)
	_, err = availableSpace(int64(4096), 101, 1, 409600)
	require.ErrorIs(t, err, ErrLimit)
	_, err = availableSpace(int64(4096), ^uint64(0), 0, 409600)
	require.ErrorIs(t, err, ErrLimit)
}
