package runtimepolicy

import (
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSharedCPUCeiling(t *testing.T) {
	for _, tc := range []struct{ n, q, p, want int64 }{
		{500000000, 0, 0, 500000000}, {0, 50000, 0, 500000000},
		{0, 1000, 3000, 333333334}, {0, -1, 0, 0}, {0, 0, 0, 0},
		{1, 1000, 100000, -1}, {0, 2000, 100, -1}, {0, math.MaxInt64, 1000, -1},
	} {
		got, err := CPUCeiling(tc.n, tc.q, tc.p)
		if tc.want < 0 {
			require.Error(t, err)
			require.Zero(t, got)
		} else {
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		}
	}
}
