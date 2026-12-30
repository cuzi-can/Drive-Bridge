package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// The Android app supplies the storage list, opens files and shows the window.

func systemRoots() []Root { return []Root{} }

func offLimits(string) bool { return false }

func finishFile(string) {}

func defaultTemp() string { return filepath.Join(os.TempDir(), "DriveBridge") }

func trash(p string) error { return os.RemoveAll(p) }

func openLocal(string) error { return errors.New("not available") }

func shellOpen(string) error { return errors.New("not available") }

func focusRunning(string) bool { return false }

func runWindow(ctx context.Context, _ *Core, _ string) { <-ctx.Done() }

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "DriveBridge:", err)
	os.Exit(1)
}
