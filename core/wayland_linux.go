//go:build linux && !android

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// A small Wayland client: just enough to talk to Hyprland, Sway and other
// desktops that let programs capture the screen and act as mouse and keyboard.

type wlConn struct {
	c       *net.UnixConn
	mu      sync.Mutex // guards writes, next and handlers
	next    uint32
	on      map[uint32]func(op uint16, m *wlMsg)
	globals map[string][]wlGlobal
	dead    chan struct{}
	err     error
}

type wlGlobal struct{ name, version uint32 }

// wlMsg reads the arguments of an event.
type wlMsg struct{ b []byte }

func (m *wlMsg) u32() uint32 {
	if len(m.b) < 4 {
		m.b = nil
		return 0
	}
	v := binary.NativeEndian.Uint32(m.b)
	m.b = m.b[4:]
	return v
}

func (m *wlMsg) i32() int32 { return int32(m.u32()) }

func (m *wlMsg) str() string {
	n := int(m.u32())
	pad := (n + 3) &^ 3
	if n == 0 || pad > len(m.b) {
		return ""
	}
	s := string(m.b[:n-1])
	m.b = m.b[pad:]
	return s
}

var errNoWayland = errors.New("this desktop does not support being controlled")

func wlConnect() (*wlConn, error) {
	name := os.Getenv("WAYLAND_DISPLAY")
	if name == "" {
		return nil, errNoWayland
	}
	if !filepath.IsAbs(name) {
		name = filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), name)
	}
	c, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: name, Net: "unix"})
	if err != nil {
		return nil, errNoWayland
	}
	w := &wlConn{c: c, next: 2, on: map[uint32]func(uint16, *wlMsg){}, globals: map[string][]wlGlobal{}, dead: make(chan struct{})}
	w.on[1] = func(op uint16, m *wlMsg) {
		if op == 0 {
			m.u32()
			code := m.u32()
			w.fail(fmt.Errorf("the desktop refused a request (%d: %s)", code, m.str()))
		}
	}
	reg := w.id(func(op uint16, m *wlMsg) {
		n := m.u32()
		if op == 0 {
			i := m.str()
			w.mu.Lock()
			w.globals[i] = append(w.globals[i], wlGlobal{n, m.u32()})
			w.mu.Unlock()
		}
	})
	go w.read()
	w.send(1, 1, reg)
	if err := w.sync(); err != nil {
		w.close()
		return nil, err
	}
	return w, nil
}

func (w *wlConn) fail(err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.err == nil {
		w.err = err
		close(w.dead)
		w.c.Close()
	}
}

func (w *wlConn) close() { w.fail(net.ErrClosed) }

func (w *wlConn) alive() bool {
	select {
	case <-w.dead:
		return false
	default:
		return true
	}
}

// id reserves an object number; f receives its events.
func (w *wlConn) id(f func(op uint16, m *wlMsg)) uint32 {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := w.next
	w.next++
	if f == nil {
		f = func(uint16, *wlMsg) {}
	}
	w.on[n] = f
	return n
}

func (w *wlConn) forget(id uint32) {
	w.mu.Lock()
	delete(w.on, id)
	w.mu.Unlock()
}

// send makes a request. Arguments are uint32, int32, int, string or wlFD.
type wlFD int

func (w *wlConn) send(obj uint32, op uint16, args ...any) {
	b := make([]byte, 8, 64)
	var oob []byte
	for _, a := range args {
		switch v := a.(type) {
		case uint32:
			b = binary.NativeEndian.AppendUint32(b, v)
		case int32:
			b = binary.NativeEndian.AppendUint32(b, uint32(v))
		case int:
			b = binary.NativeEndian.AppendUint32(b, uint32(int32(v)))
		case string:
			b = binary.NativeEndian.AppendUint32(b, uint32(len(v)+1))
			b = append(b, v...)
			b = append(b, make([]byte, 4-len(v)%4)...)
		case wlFD:
			oob = unix.UnixRights(int(v))
		}
	}
	binary.NativeEndian.PutUint32(b, obj)
	binary.NativeEndian.PutUint32(b[4:], uint32(len(b))<<16|uint32(op))
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.err == nil {
		w.c.WriteMsgUnix(b, oob, nil)
	}
}

func (w *wlConn) read() {
	buf := make([]byte, 0, 1<<16)
	tmp := make([]byte, 1<<16)
	oob := make([]byte, 256)
	for {
		n, on, _, _, err := w.c.ReadMsgUnix(tmp, oob)
		if err != nil || n == 0 {
			w.fail(errors.New("the desktop closed the connection"))
			return
		}
		if on > 0 { // keyboard layouts and such, which we do not use
			if ms, err := unix.ParseSocketControlMessage(oob[:on]); err == nil {
				for _, m := range ms {
					if fds, err := unix.ParseUnixRights(&m); err == nil {
						for _, fd := range fds {
							unix.Close(fd)
						}
					}
				}
			}
		}
		buf = append(buf, tmp[:n]...)
		for len(buf) >= 8 {
			obj := binary.NativeEndian.Uint32(buf)
			h := binary.NativeEndian.Uint32(buf[4:])
			size := int(h >> 16)
			if size < 8 || len(buf) < size {
				break
			}
			w.mu.Lock()
			f := w.on[obj]
			w.mu.Unlock()
			if f != nil {
				f(uint16(h), &wlMsg{append([]byte(nil), buf[8:size]...)})
			}
			buf = buf[:copy(buf, buf[size:])]
		}
	}
}

// sync waits until the desktop has handled everything sent so far.
func (w *wlConn) sync() error {
	done := make(chan struct{})
	id := w.id(func(uint16, *wlMsg) { close(done) })
	w.send(1, 0, id)
	defer w.forget(id)
	select {
	case <-done:
		return nil
	case <-w.dead:
		return w.err
	case <-time.After(5 * time.Second):
		return errors.New("the desktop does not answer")
	}
}

func (w *wlConn) has(iface string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.globals[iface]) > 0
}

// bind gets a global object, or 0 if the desktop does not have it.
func (w *wlConn) bind(iface string, version uint32, f func(uint16, *wlMsg)) uint32 {
	w.mu.Lock()
	g := w.globals[iface]
	w.mu.Unlock()
	if len(g) == 0 {
		return 0
	}
	return w.bindOne(iface, g[0], version, f)
}

func (w *wlConn) bindOne(iface string, g wlGlobal, version uint32, f func(uint16, *wlMsg)) uint32 {
	id := w.id(f)
	w.send(2, 0, g.name, iface, min(version, g.version), id)
	return id
}

// shmem is memory shared with the desktop.
type shmem struct {
	fd  int
	mem []byte
}

func newShmem(size int) (*shmem, error) {
	fd, err := unix.MemfdCreate("drivebridge", unix.MFD_CLOEXEC)
	if err != nil {
		return nil, err
	}
	if err := unix.Ftruncate(fd, int64(size)); err != nil {
		unix.Close(fd)
		return nil, err
	}
	m, err := unix.Mmap(fd, 0, size, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
	if err != nil {
		unix.Close(fd)
		return nil, err
	}
	return &shmem{fd, m}, nil
}

func (s *shmem) free() {
	if s != nil {
		unix.Munmap(s.mem)
		unix.Close(s.fd)
	}
}

// waylandOutput is a monitor as one connection knows it.
type waylandOutput struct {
	id   uint32
	x, y int
	w, h int
}

func (w *wlConn) outputs() []*waylandOutput {
	w.mu.Lock()
	gs := append([]wlGlobal(nil), w.globals["wl_output"]...)
	w.mu.Unlock()
	var out []*waylandOutput
	for _, g := range gs {
		o := &waylandOutput{}
		o.id = w.bindOne("wl_output", g, 2, func(op uint16, m *wlMsg) {
			switch op {
			case 0:
				o.x, o.y = int(m.i32()), int(m.i32())
			case 1:
				if m.u32()&1 != 0 {
					o.w, o.h = int(m.i32()), int(m.i32())
				}
			}
		})
		out = append(out, o)
	}
	w.sync()
	return out
}

var (
	supportOnce sync.Once
	supported   bool
)

// screenSupported reports whether this desktop offers what control needs.
func screenSupported() bool {
	supportOnce.Do(func() {
		w, err := wlConnect()
		if err != nil {
			return
		}
		defer w.close()
		supported = w.has("zwlr_screencopy_manager_v1") && w.has("zwlr_virtual_pointer_manager_v1") && w.has("zwp_virtual_keyboard_manager_v1")
	})
	return supported
}
