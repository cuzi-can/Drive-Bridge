//go:build !android

package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// focusRunning opens another window of an app that is already running.
func focusRunning(dataDir string) bool {
	b, err := os.ReadFile(filepath.Join(dataDir, "running"))
	if err != nil {
		return false
	}
	url := string(b)
	cl := http.Client{Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r, err := cl.Get(url)
	if err != nil {
		return false
	}
	r.Body.Close()
	if r.StatusCode != http.StatusSeeOther {
		return false
	}
	if cmd := browser(url, dataDir); cmd == nil || cmd.Start() != nil {
		shellOpen(url)
	}
	return true
}

// runWindow shows the interface in its own window and returns when it closes.
func runWindow(ctx context.Context, c *Core, url string) {
	exited := make(chan struct{})
	cmd := browser(url, c.dataDir)
	if cmd != nil && cmd.Start() == nil {
		go func() { cmd.Wait(); close(exited) }()
	} else {
		cmd = nil
		if err := shellOpen(url); err != nil {
			fatal(errors.New("no web browser was found to show the window"))
		}
	}
	start := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.quit:
			return
		case <-time.After(time.Second):
		}
		c.mu.Lock()
		ever, gone := c.uiEver, c.uiGone
		c.mu.Unlock()
		if !ever {
			if time.Since(start) > 2*time.Minute {
				return
			}
			continue
		}
		if gone.IsZero() {
			continue
		}
		wait := 30 * time.Second
		select {
		case <-exited:
			wait = 4 * time.Second
		default:
		}
		if time.Since(gone) > wait {
			return
		}
	}
}
