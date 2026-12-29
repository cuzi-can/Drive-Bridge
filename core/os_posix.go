//go:build !windows

package main

import (
	"errors"
	"syscall"
)

const caseInsensitive = false

func diskSpace(p string) (total, free uint64) {
	var s syscall.Statfs_t
	if syscall.Statfs(p, &s) != nil {
		return 0, 0
	}
	return s.Blocks * uint64(s.Bsize), s.Bavail * uint64(s.Bsize)
}

func crossDevice(err error) bool { return errors.Is(err, syscall.EXDEV) }
