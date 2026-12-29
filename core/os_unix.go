//go:build !windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

const caseInsensitive = false

func systemRoots() []Root {
	if h, err := os.UserHomeDir(); err == nil && h != "/" {
		return []Root{{Name: "Home", Path: h}}
	}
	return []Root{}
}

func diskSpace(p string) (total, free uint64) {
	var s syscall.Statfs_t
	if syscall.Statfs(p, &s) != nil {
		return 0, 0
	}
	return s.Blocks * uint64(s.Bsize), s.Bavail * uint64(s.Bsize)
}

func crossDevice(err error) bool { return errors.Is(err, syscall.EXDEV) }

func trash(p string) error { return os.RemoveAll(p) }

func openLocal(p string) error { return exec.Command("xdg-open", p).Start() }

func focusRunning(string) bool { return false }

func runWindow(ctx context.Context, c *Core, url string) {
	fmt.Println("UI " + url)
	exec.Command("xdg-open", url).Start()
	<-ctx.Done()
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "DriveBridge:", err)
	os.Exit(1)
}
