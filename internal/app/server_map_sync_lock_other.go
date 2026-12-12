//go:build !windows

package app

import (
	"errors"
	"syscall"
)

func isSyncFileInUse(err error) bool {
	return errors.Is(err, syscall.EBUSY)
}
