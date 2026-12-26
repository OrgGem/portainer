package runtimepolicy

import (
	"errors"
	"math"
)

// CPUCeiling returns a conservative nanocore reservation, rounding CFS
// fractions up. Zero means unlimited. Invalid Docker settings must not be
// treated as a small positive quota when comparing host budgets.
func CPUCeiling(nanoCPUs, quota, period int64) (int64, error) {
	if nanoCPUs < 0 || quota < -1 || period < 0 || nanoCPUs > 0 && quota > 0 {
		return 0, errors.New("invalid or ambiguous Docker CPU limits")
	}
	if quota <= 0 {
		return nanoCPUs, nil
	}
	if period == 0 {
		period = 100000
	}
	if period < 1000 || period > 1000000 {
		return 0, errors.New("invalid current container CPU period")
	}
	if quota > quotaForCPU(math.MaxInt64, period) {
		return 0, errors.New("Docker CPU quota out of range")
	}
	return nanoForQuota(quota, period), nil
}
