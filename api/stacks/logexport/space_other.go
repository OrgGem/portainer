//go:build !linux

package logexport

import "os"

func boundedSpace(_ *os.File, _ int64) (int64, error) { return 0, ErrStorage }
