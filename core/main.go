// DriveBridge core: the same program runs inside the Windows app and the Android app.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

func main() {
	var (
		android  = flag.Bool("android", false, "hosted by the Android app: control lines on stdin, URL on stdout")
		headless = flag.Bool("headless", false, "do not open a window; print the URL")
		name     = flag.String("name", "", "device name")
		dataDir  = flag.String("data", "", "settings folder")
		tempDir  = flag.String("temp", "", "temporary folder")
		port     = flag.Int("port", 47810, "port for the other device")
		udp      = flag.Int("udp", 47810, "discovery port")
		roots    = flag.String("roots", "", "share only these folders (path list)")
	)
	flag.Parse()

	if *name == "" {
		*name, _ = os.Hostname()
	}
	if *dataDir == "" {
		d, err := os.UserConfigDir()
		if err != nil {
			fatal(err)
		}
		*dataDir = filepath.Join(d, "DriveBridge")
	}
	if *tempDir == "" {
		*tempDir = defaultTemp()
	}
	if err := os.MkdirAll(*dataDir, 0o700); err != nil {
		fatal(err)
	}
	if !*android && !*headless && focusRunning(*dataDir) {
		return
	}
	if *roots != "" {
		var r []Root
		for _, p := range filepath.SplitList(*roots) {
			r = append(r, Root{Name: filepath.Base(p), Path: filepath.Clean(p)})
		}
		setRoots(r)
	}
	platform := runtime.GOOS
	if *android {
		platform = "android"
	}
	c, err := newCore(*name, platform, *dataDir, *tempDir, *udp)
	if err != nil {
		fatal(err)
	}
	c.clearTemp()
	if *android {
		touched = func(paths ...string) {
			for _, p := range paths {
				if !strings.ContainsAny(p, "\r\n") {
					fmt.Println("SCAN " + p)
				}
			}
		}
		go readControl(c)
	}
	if err := c.listen(*port); err != nil {
		fatal(err)
	}
	url, err := c.serveUI()
	if err != nil {
		fatal(err)
	}
	go c.discover()
	go c.autoConnect()
	go c.resumeAway()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *android || *headless {
		fmt.Println("UI " + url)
		select {
		case <-ctx.Done():
		case <-c.quit:
		}
	} else {
		os.WriteFile(filepath.Join(*dataDir, "running"), []byte(url), 0o600)
		runWindow(ctx, c, url)
		os.Remove(filepath.Join(*dataDir, "running"))
	}
	c.stopViewing(nil)
	c.disconnect(false)
	c.clearTemp()
}

// readControl receives network and storage information that only Java code can
// look up on Android. When the app goes away stdin closes and so do we.
func readControl(c *Core) {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var m struct {
			Nets  []string
			Roots []Root
			Ifs   []androidIf
			Def   string
		}
		if json.Unmarshal([]byte(strings.TrimSpace(sc.Text())), &m) != nil {
			continue
		}
		if m.Roots != nil {
			setRoots(m.Roots)
		}
		if m.Nets != nil {
			setNets(m.Nets)
		}
		if m.Ifs != nil {
			setInterfaces(m.Ifs, m.Def)
		}
		c.changed()
	}
	close(c.quit)
}
