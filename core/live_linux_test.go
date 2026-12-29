//go:build linux && !android

package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// These tests need a real desktop with the wlroots protocols, such as Sway or
// Hyprland, and are skipped without DRIVEBRIDGE_LIVE. They type and click.

func live(t *testing.T) string {
	if os.Getenv("DRIVEBRIDGE_LIVE") == "" {
		t.Skip("needs a desktop")
	}
	d := os.Getenv("DRIVEBRIDGE_LIVE")
	if !screenSupported() {
		t.Fatal("this desktop is not supported")
	}
	return d
}

func start(t *testing.T, name string, args ...string) (*exec.Cmd, func() string) {
	c := exec.Command(name, args...)
	var out bytes.Buffer
	f := filepath.Join(t.TempDir(), "log")
	w, _ := os.Create(f)
	c.Stdout, c.Stderr = w, w
	_ = out
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Process.Kill(); c.Wait() })
	return c, func() string { b, _ := os.ReadFile(f); return string(b) }
}

func waitFor(t *testing.T, what string, f func() bool) {
	for i := 0; i < 80; i++ {
		if f() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("never happened: ", what)
}

func TestLiveKeysAndMouse(t *testing.T) {
	live(t)
	_, log := start(t, "stdbuf", "-oL", "wev")
	time.Sleep(2 * time.Second)
	m := monitors()[0]
	h := &heldInput{}
	do := func(e ...InputEvent) {
		for _, x := range e {
			inject(m, x, h)
		}
	}
	do(InputEvent{T: "move", X: .4, Y: .4}) // this machine had no mouse until now
	time.Sleep(time.Second)
	do(InputEvent{T: "click", X: .5, Y: .5})
	time.Sleep(time.Second)
	if !strings.Contains(log(), "button: 272") {
		t.Log(log())
	}
	waitFor(t, "click", func() bool {
		return strings.Contains(log(), "state: 1 (pressed)") && strings.Contains(log(), "button: 272")
	})
	do(InputEvent{T: "press", S: "W"})
	time.Sleep(1200 * time.Millisecond)
	do(InputEvent{T: "press", S: "Shift"}, InputEvent{T: "press", S: "Space"})
	time.Sleep(200 * time.Millisecond)
	h.release()
	do(InputEvent{T: "press", S: "~"}, InputEvent{T: "lift", S: "~"}, InputEvent{T: "wheel", DY: -120})
	time.Sleep(500 * time.Millisecond)
	l := log()
	t.Log(l)
	count := func(s string) int { return strings.Count(l, s) }
	if count("key: 25; state: 1 (pressed)") != 1 || count("key: 25; state: 0 (released)") != 1 {
		t.Error("W was not held once and released once")
	}
	if count("key: 65; state: 1") != 1 || count("key: 65; state: 0") != 1 || count("key: 50; state: 0") < 1 {
		t.Error("Shift and Space")
	}
	if count("key: 49; state: 1") != 1 || !strings.Contains(l, "asciitilde") {
		t.Error("~ is not a real key")
	}
	if !strings.Contains(l, "axis: 0 (vertical)") {
		t.Error("wheel")
	}
}

func TestLiveTyping(t *testing.T) {
	d := live(t)
	f := filepath.Join(d, "typed")
	os.Remove(f)
	start(t, "foot", "--fullscreen", "sh", "-c", "cat > "+f)
	time.Sleep(2 * time.Second)
	const text = "Hello World ~!@#$%^&*()_+{}|:\"<>? é😀日本 done"
	h := &heldInput{}
	inject(monitors()[0], InputEvent{T: "text", S: text + "\n"}, h)
	inject(monitors()[0], InputEvent{T: "text", S: "abc"}, h)
	inject(monitors()[0], InputEvent{T: "key", S: "Backspace"}, h)
	inject(monitors()[0], InputEvent{T: "text", S: "\n"}, h)
	time.Sleep(time.Second)
	inject(monitors()[0], InputEvent{T: "text", S: "d", M: []string{"Ctrl"}}, h)
	time.Sleep(500 * time.Millisecond)
	b, _ := os.ReadFile(f)
	if string(b) != text+"\nab\n" {
		t.Fatalf("got %q", b)
	}
}

func TestLiveSign(t *testing.T) {
	live(t)
	clicked := make(chan bool, 4)
	s := showSign("Test phone is controlling this PC", func() { clicked <- true })
	defer s.close()
	time.Sleep(time.Second)
	m := monitors()[0]
	inject(m, InputEvent{T: "click", X: .5, Y: 1 - 25/float64(m.H)}, &heldInput{})
	select {
	case <-clicked:
	case <-time.After(3 * time.Second):
		t.Fatal("clicking the label did nothing")
	}
}

type ui struct {
	c    http.Client
	base string
}

func openUI(t *testing.T, log func() string) *ui {
	var url string
	waitFor(t, "start", func() bool {
		_, u, ok := strings.Cut(log(), "UI ")
		url = strings.TrimSpace(strings.SplitN(u, "\n", 2)[0])
		return ok && strings.Contains(u, "\n")
	})
	j, _ := cookiejar.New(nil)
	u := &ui{c: http.Client{Jar: j}, base: url[:strings.Index(url, "/?")]}
	r, err := u.c.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	return u
}

func (u *ui) post(act string, v any) string {
	b, _ := json.Marshal(v)
	q, _ := http.NewRequest("POST", u.base+"/api/"+act, bytes.NewReader(b))
	q.Header.Set("X-DriveBridge", "1")
	r, err := u.c.Do(q)
	if err != nil {
		return err.Error()
	}
	defer r.Body.Close()
	x, _ := io.ReadAll(r.Body)
	return string(x)
}

func (u *ui) state() (s struct {
	Link    *struct{ ID string }
	Pairing *struct{ Code string }
}) {
	r, err := u.c.Get(u.base + "/api/events")
	if err != nil {
		return
	}
	defer r.Body.Close()
	b := make([]byte, 1<<16)
	n, _ := r.Body.Read(b)
	json.Unmarshal(bytes.TrimPrefix(b[:n], []byte("data: ")), &s)
	return
}

// TestLiveWholeWay runs the finished program twice, as PC and as phone, and
// watches the screen over the real connection.
func TestLiveWholeWay(t *testing.T) {
	d := live(t)
	bin := os.Getenv("DRIVEBRIDGE_BIN")
	start(t, "foot", "--fullscreen", "sh", "-c", "i=0; while :; do i=$((i+1)); printf '\\033[%dm%s %s %s %s\\n' $((31+i%6)) $i$i$i$i $i$i$i$i $i$i$i$i $i$i$i; sleep 0.004; done")
	_, pl := start(t, bin, "-headless", "-name", "arch", "-data", t.TempDir(), "-roots", d, "-port", "47920", "-udp", "47921")
	ph := exec.Command(bin, "-android", "-name", "phone", "-data", t.TempDir(), "-temp", t.TempDir(), "-port", "47930", "-udp", "47931")
	in, _ := ph.StdinPipe()
	lf := filepath.Join(t.TempDir(), "ph")
	w, _ := os.Create(lf)
	ph.Stdout, ph.Stderr = w, w
	if err := ph.Start(); err != nil {
		t.Fatal(err)
	}
	defer ph.Process.Kill()
	defer in.Close()
	pc := openUI(t, pl)
	phone := openUI(t, func() string { b, _ := os.ReadFile(lf); return string(b) })
	phone.post("connect", map[string]any{"addr": "127.0.0.1:47920"})
	waitFor(t, "pairing", func() bool { return pc.state().Pairing != nil && phone.state().Pairing != nil })
	pc.post("decide", map[string]any{"ok": true})
	phone.post("decide", map[string]any{"ok": true})
	waitFor(t, "link", func() bool { return pc.state().Link != nil })
	if r := phone.post("input", map[string]any{"ev": []any{}}); !strings.Contains(r, "switched off") {
		t.Fatal("control must be off at first: ", r)
	}
	pc.post("control", map[string]any{"id": pc.state().Link.ID, "ok": true})
	r, err := phone.c.Get(phone.base + "/api/video?m=0")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		b, _ := io.ReadAll(r.Body)
		t.Fatal(string(b))
	}
	var video []byte
	pictures := 0
	var from time.Time
	var wh string
	for start := time.Now(); time.Since(start) < 8*time.Second; {
		var h [13]byte
		if _, err := io.ReadFull(r.Body, h[:]); err != nil {
			t.Fatal(err)
		}
		b := make([]byte, binary.BigEndian.Uint32(h[:])-9)
		io.ReadFull(r.Body, b)
		n, kind := binary.BigEndian.Uint32(h[4:]), h[8]
		if kind == packetMessage {
			t.Fatal(string(b))
		}
		if kind <= packetKey {
			wh = fmt.Sprintf("%dx%d", binary.BigEndian.Uint16(h[9:]), binary.BigEndian.Uint16(h[11:]))
			video = append(video, b...)
			if pictures++; pictures == 30 {
				from = time.Now()
			}
		}
		go func() {
			if r, err := phone.c.Get(fmt.Sprintf("%s/api/seen?n=%d", phone.base, n)); err == nil {
				r.Body.Close()
			}
		}()
	}
	if pictures < 60 {
		t.Fatal("only ", pictures, " pictures")
	}
	t.Logf("RESULT %s, %.1f pictures a second, %d kB", wh, float64(pictures-30)/time.Since(from).Seconds(), len(video)/1000)
	os.WriteFile(filepath.Join(d, "screen.h264"), video, 0o644)
	if r := phone.post("input", map[string]any{"ev": []InputEvent{{T: "press", S: "A"}, {T: "lift", S: "A"}}}); r != "true\n" {
		t.Error(r)
	}
}
