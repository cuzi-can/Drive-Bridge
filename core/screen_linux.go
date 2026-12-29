//go:build linux && !android

package main

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

// ---- monitors

var (
	deskMu   sync.Mutex
	deskConn *wlConn
	deskMons []Monitor
	deskAt   time.Time
)

func monitors() []Monitor {
	deskMu.Lock()
	defer deskMu.Unlock()
	if deskConn != nil && deskConn.alive() && time.Since(deskAt) < 2*time.Second {
		return deskMons
	}
	if deskConn != nil {
		deskConn.close()
	}
	deskConn, deskMons = nil, nil
	w, err := wlConnect()
	if err != nil {
		return nil
	}
	for _, o := range w.outputs() {
		if o.w > 0 && o.h > 0 {
			deskMons = append(deskMons, Monitor{o.x, o.y, o.w, o.h})
		}
	}
	deskConn, deskAt = w, time.Now()
	return deskMons
}

// outputFor finds the same monitor on another connection.
func outputFor(list []*waylandOutput, m Monitor) *waylandOutput {
	for _, o := range list {
		if o.x == m.X && o.y == m.Y && o.w == m.W && o.h == m.H {
			return o
		}
	}
	return nil
}

// ---- pictures of the screen

type grabber struct {
	limit int

	w       *wlConn
	manager uint32
	shm     uint32
	outs    []*waylandOutput
	mem     *shmem
	buffer  uint32
	key     [4]uint32 // format, width, height, stride of the buffer
	bgra    []byte
	small   []byte
}

func (g *grabber) free() {
	if g.w != nil {
		g.w.close()
	}
	g.mem.free()
	*g = grabber{limit: g.limit}
}

var errCapture = errors.New("the PC's screen is not available right now. It may be locked")

func (g *grabber) grab(m Monitor) ([]byte, int, int, error) {
	if g.w == nil || !g.w.alive() {
		g.free()
		w, err := wlConnect()
		if err != nil {
			return nil, 0, 0, err
		}
		g.w = w
		g.manager = w.bind("zwlr_screencopy_manager_v1", 3, nil)
		g.shm = w.bind("wl_shm", 1, nil)
		g.outs = w.outputs()
	}
	if g.manager == 0 || g.shm == 0 {
		return nil, 0, 0, errNoWayland
	}
	o := outputFor(g.outs, m)
	if o == nil {
		g.free()
		return nil, 0, 0, errCapture
	}
	kinds := make(chan [4]uint32, 8)
	result := make(chan bool, 2)
	flags := uint32(0)
	frame := g.w.id(func(op uint16, e *wlMsg) {
		switch op {
		case 0:
			select {
			case kinds <- [4]uint32{e.u32(), e.u32(), e.u32(), e.u32()}:
			default:
			}
		case 1:
			flags = e.u32()
		case 2, 3:
			select {
			case result <- op == 2:
			default:
			}
		}
	})
	g.w.send(g.manager, 0, frame, 1, o.id)
	defer func() {
		g.w.send(frame, 1)
		g.w.forget(frame)
	}()
	var k [4]uint32
	select {
	case k = <-kinds:
	case <-result:
		return nil, 0, 0, errCapture
	case <-g.w.dead:
		return nil, 0, 0, errCapture
	case <-time.After(2 * time.Second):
		return nil, 0, 0, errCapture
	}
	if g.buffer == 0 || k != g.key {
		if g.buffer != 0 {
			g.w.send(g.buffer, 0)
			g.mem.free()
			g.mem, g.buffer = nil, 0
		}
		size := int(k[3]) * int(k[2])
		mem, err := newShmem(size)
		if err != nil {
			return nil, 0, 0, err
		}
		pool := g.w.id(nil)
		g.w.send(g.shm, 0, pool, wlFD(mem.fd), size)
		g.buffer = g.w.id(nil)
		g.w.send(pool, 0, g.buffer, 0, k[1], k[2], k[3], k[0])
		g.w.send(pool, 1)
		g.mem, g.key = mem, k
	}
	g.w.send(frame, 0, g.buffer)
	select {
	case ok := <-result:
		if !ok {
			return nil, 0, 0, errCapture
		}
	case <-g.w.dead:
		return nil, 0, 0, errCapture
	case <-time.After(2 * time.Second):
		return nil, 0, 0, errCapture
	}
	w, h := int(k[1]), int(k[2])
	if len(g.bgra) != w*h*4 {
		g.bgra = make([]byte, w*h*4)
	}
	if !toBGRA(g.bgra, g.mem.mem, w, h, int(k[3]), k[0], flags&1 != 0) {
		return nil, 0, 0, fmt.Errorf("this desktop's picture format is not supported (%08x)", k[0])
	}
	ow, oh := w, h
	if g.limit > 0 {
		if long := max(w, h); long > g.limit {
			ow, oh = w*g.limit/long, h*g.limit/long
		}
		ow, oh = ow&^1, oh&^1
	} else if w > 2560 {
		ow, oh = 2560, h*2560/w
	}
	if ow == w && oh == h {
		return g.bgra, w, h, nil
	}
	if len(g.small) != ow*oh*4 {
		g.small = make([]byte, ow*oh*4)
	}
	shrink(g.small, ow, oh, g.bgra, w, h)
	return g.small, ow, oh, nil
}

// inRows splits work on a picture between several processors.
func inRows(h int, f func(from, to int)) {
	const parts = 8
	var wg sync.WaitGroup
	for i := 0; i < parts; i++ {
		a, b := h*i/parts, h*(i+1)/parts
		if a < b {
			wg.Add(1)
			go func() { defer wg.Done(); f(a, b) }()
		}
	}
	wg.Wait()
}

// toBGRA turns the formats desktops use into the one used here.
func toBGRA(dst, src []byte, w, h, stride int, format uint32, flip bool) bool {
	var conv func(d, s []byte)
	ten := func(first, last int) func(d, s []byte) {
		return func(d, s []byte) {
			for i := 0; i+3 < len(d); i += 4 {
				v := uint32(s[i]) | uint32(s[i+1])<<8 | uint32(s[i+2])<<16 | uint32(s[i+3])<<24
				d[i+first], d[i+1], d[i+last], d[i+3] = byte(v>>2), byte(v>>12), byte(v>>22), 255
			}
		}
	}
	switch format {
	case 0, 1: // ARGB8888, XRGB8888
		conv = func(d, s []byte) { copy(d, s) }
	case 0x34324258, 0x34324241: // XBGR8888, ABGR8888
		conv = func(d, s []byte) {
			for i := 0; i+3 < len(d); i += 4 {
				d[i], d[i+1], d[i+2], d[i+3] = s[i+2], s[i+1], s[i], 255
			}
		}
	case 0x30335258, 0x30335241: // XRGB2101010, ARGB2101010
		conv = ten(0, 2)
	case 0x30334258, 0x30334241: // XBGR2101010, ABGR2101010
		conv = ten(2, 0)
	default:
		return false
	}
	if stride < w*4 || len(src) < stride*h {
		return false
	}
	inRows(h, func(from, to int) {
		for y := from; y < to; y++ {
			sy := y
			if flip {
				sy = h - 1 - y
			}
			conv(dst[y*w*4:][:w*4], src[sy*stride:][:w*4])
		}
	})
	return true
}

// shrink averages the pixels that fall into each smaller one.
func shrink(dst []byte, dw, dh int, src []byte, sw, sh int) {
	inRows(dh, func(from, to int) {
		for y := from; y < to; y++ {
			y1 := y * sh / dh
			y2 := max(y1+1, min(sh, ((y+1)*sh+dh-1)/dh))
			for x := 0; x < dw; x++ {
				x1 := x * sw / dw
				x2 := max(x1+1, min(sw, ((x+1)*sw+dw-1)/dw))
				var b, g, r, n uint32
				for j := y1; j < y2; j++ {
					row := src[(j*sw+x1)*4 : (j*sw+x2)*4]
					for i := 0; i+3 < len(row); i += 4 {
						b += uint32(row[i])
						g += uint32(row[i+1])
						r += uint32(row[i+2])
						n++
					}
				}
				d := dst[(y*dw+x)*4:][:4]
				d[0], d[1], d[2], d[3] = byte(b/n), byte(g/n), byte(r/n), 255
			}
		}
	})
}

// ---- mouse and keyboard

// Codes from the kernel's input-event-codes.h. Games see these directly.
var linuxKeys = map[string]uint16{
	"Esc": 1, "1": 2, "2": 3, "3": 4, "4": 5, "5": 6, "6": 7, "7": 8, "8": 9, "9": 10, "0": 11, "-": 12, "=": 13, "Backspace": 14, "Tab": 15,
	"Q": 16, "W": 17, "E": 18, "R": 19, "T": 20, "Y": 21, "U": 22, "I": 23, "O": 24, "P": 25, "[": 26, "]": 27, "Enter": 28, "Ctrl": 29,
	"A": 30, "S": 31, "D": 32, "F": 33, "G": 34, "H": 35, "J": 36, "K": 37, "L": 38, ";": 39, "'": 40, "`": 41, "Shift": 42, "\\": 43,
	"Z": 44, "X": 45, "C": 46, "V": 47, "B": 48, "N": 49, "M": 50, ",": 51, ".": 52, "/": 53, "Alt": 56, "Space": 57, "Caps": 58,
	"F1": 59, "F2": 60, "F3": 61, "F4": 62, "F5": 63, "F6": 64, "F7": 65, "F8": 66, "F9": 67, "F10": 68, "F11": 87, "F12": 88,
	"Up": 103, "Left": 105, "Right": 106, "Down": 108, "Del": 111, "Win": 125,
}

const withShift, shiftFrom = `~!@#$%^&*()_+{}|:"<>?`, "`1234567890-=[]\\;',./"

func keyFor(k string) (heldKey, bool) {
	if c := linuxKeys[k]; c != 0 {
		return heldKey{code: c}, true
	}
	if len(k) != 1 {
		return heldKey{}, false
	}
	if i := strings.Index(withShift, k); i >= 0 {
		return heldKey{code: linuxKeys[shiftFrom[i:i+1]], shift: true}, true
	}
	switch c := k[0]; {
	case c >= 'a' && c <= 'z':
		return heldKey{code: linuxKeys[strings.ToUpper(k)]}, true
	case c == ' ':
		return heldKey{code: linuxKeys["Space"]}, true
	}
	return heldKey{}, false
}

var modBits = map[uint16]uint32{42: 1, 29: 4, 56: 8, 125: 64}

const usKeymap = `xkb_keymap {
xkb_keycodes { include "evdev+aliases(qwerty)" };
xkb_types { include "complete" };
xkb_compat { include "complete" };
xkb_symbols { include "pc+us+inet(evdev)" };
};
`

type inputDevice struct {
	w        *wlConn
	pointers map[Monitor]uint32
	manager  uint32
	seat     uint32
	outs     []*waylandOutput
	keys     uint32 // keyboard with a normal layout
	other    uint32 // keyboard for characters that layout lacks
	mods     uint32
	pointer  uint32
	start    time.Time
	dx, dy   int
}

var (
	inputMu sync.Mutex
	input   *inputDevice
)

func (d *inputDevice) now() uint32 { return uint32(time.Since(d.start).Milliseconds()) }

func (d *inputDevice) keymap(kb uint32, text string) error {
	m, err := newShmem(len(text) + 1)
	if err != nil {
		return err
	}
	defer m.free()
	copy(m.mem, text)
	d.w.send(kb, 0, 1, wlFD(m.fd), len(text)+1)
	return nil
}

func device() *inputDevice {
	if input != nil && input.w.alive() {
		return input
	}
	input = nil
	w, err := wlConnect()
	if err != nil {
		return nil
	}
	d := &inputDevice{w: w, start: time.Now(), pointers: map[Monitor]uint32{}}
	d.seat = w.bind("wl_seat", 1, nil)
	d.manager = w.bind("zwlr_virtual_pointer_manager_v1", 2, nil)
	kb := w.bind("zwp_virtual_keyboard_manager_v1", 1, nil)
	if d.seat == 0 || d.manager == 0 || kb == 0 {
		w.close()
		return nil
	}
	d.outs = w.outputs()
	d.addPointers()
	d.keys = w.id(nil)
	w.send(kb, 0, d.seat, d.keys)
	d.other = w.id(nil)
	w.send(kb, 0, d.seat, d.other)
	if d.keymap(d.keys, usKeymap) != nil || d.keymap(d.other, usKeymap) != nil || w.sync() != nil {
		w.close()
		return nil
	}
	input = d
	return d
}

func (d *inputDevice) key(code uint16, down bool) {
	state := uint32(0)
	if down {
		state = 1
	}
	d.w.send(d.keys, 1, d.now(), uint32(code), state)
	if bit := modBits[code]; bit != 0 {
		if down {
			d.mods |= bit
		} else {
			d.mods &^= bit
		}
		d.w.send(d.keys, 2, d.mods, 0, 0, 0)
	}
}

func (d *inputDevice) press(code uint16) { d.key(code, true); d.key(code, false) }

// typeOther types characters that the normal layout has no key for, by giving
// the second keyboard a layout made of exactly those characters.
func (d *inputDevice) typeOther(text []rune) {
	var uniq []rune
	for _, r := range text {
		if !slices.Contains(uniq, r) {
			uniq = append(uniq, r)
		}
	}
	var codes, syms strings.Builder
	for i, r := range uniq {
		fmt.Fprintf(&codes, "<K%d> = %d;\n", i, i+9)
		fmt.Fprintf(&syms, "key <K%d> {[ U%04X ]};\n", i, r)
	}
	d.keymap(d.other, fmt.Sprintf(`xkb_keymap {
xkb_keycodes "(unnamed)" { minimum = 8; maximum = %d;
%s};
xkb_types "(unnamed)" { include "complete" };
xkb_compatibility "(unnamed)" { include "complete" };
xkb_symbols "(unnamed)" {
%s};
};
`, len(uniq)+9, codes.String(), syms.String()))
	d.w.sync()
	for _, r := range text {
		c := uint32(slices.Index(uniq, r) + 1)
		d.w.send(d.other, 1, d.now(), c, 1)
		d.w.send(d.other, 1, d.now(), c, 0)
		time.Sleep(2 * time.Millisecond)
	}
	d.w.sync()
}

// addPointers makes a mouse for each monitor. Doing it early gives programs time
// to notice them before the first click.
func (d *inputDevice) addPointers() {
	for _, o := range d.outs {
		m := Monitor{o.x, o.y, o.w, o.h}
		if d.pointers[m] == 0 {
			d.pointers[m] = d.w.id(nil)
			d.w.send(d.manager, 2, d.seat, o.id, d.pointers[m])
		}
	}
}

func (d *inputDevice) moveTo(m Monitor, x, y float64) {
	p := d.pointers[m]
	if p == 0 {
		d.outs = d.w.outputs()
		d.addPointers()
		if p = d.pointers[m]; p == 0 {
			return
		}
	}
	d.pointer = p
	at := func(f float64) uint32 { return uint32(max(0, min(1, f)) * 65535) }
	d.w.send(p, 1, d.now(), at(x), at(y), uint32(65536), uint32(65536))
	d.w.send(p, 4)
}

func (d *inputDevice) button(b int, down bool) {
	if d.pointer == 0 {
		return
	}
	state := uint32(0)
	if down {
		state = 1
	}
	d.w.send(d.pointer, 2, d.now(), uint32(0x110+b), state)
	d.w.send(d.pointer, 4)
}

// wheel scrolls in whole clicks, which every program and game understands.
func (d *inputDevice) wheel(axis uint32, sum *int, by int) {
	*sum += max(-6000, min(6000, by))
	n := *sum / 120
	*sum -= n * 120
	if n == 0 || d.pointer == 0 {
		return
	}
	d.w.send(d.pointer, 5, uint32(0))
	d.w.send(d.pointer, 7, d.now(), axis, int32(n*15*256), int32(n))
	d.w.send(d.pointer, 4)
}

func (h *heldInput) shifted() bool {
	if _, ok := h.keys["Shift"]; ok {
		return true
	}
	for _, k := range h.keys {
		if k.shift {
			return true
		}
	}
	return false
}

func (h *heldInput) down(d *inputDevice, k string) {
	if _, down := h.keys[k]; down || len(h.keys) > 15 {
		return
	}
	hk, ok := keyFor(k)
	if !ok {
		if r := []rune(k); len(r) == 1 && r[0] >= 32 {
			d.typeOther(r)
		}
		return
	}
	if hk.shift && !h.shifted() {
		d.key(42, true)
	}
	if h.keys == nil {
		h.keys = map[string]heldKey{}
	}
	h.keys[k] = hk
	d.key(hk.code, true)
}

func (h *heldInput) up(d *inputDevice, k string) {
	hk, down := h.keys[k]
	if !down {
		return
	}
	delete(h.keys, k)
	if k != "Shift" || !h.shifted() {
		d.key(hk.code, false)
	}
	if hk.shift && !h.shifted() {
		d.key(42, false)
	}
}

func (h *heldInput) release() {
	inputMu.Lock()
	defer inputMu.Unlock()
	if h.empty() {
		return
	}
	d := input
	if d == nil {
		*h = heldInput{}
		return
	}
	for k := range h.keys {
		h.up(d, k)
	}
	for b := range h.buttons {
		if h.buttons[b] {
			d.button(b, false)
			h.buttons[b] = false
		}
	}
}

// repeat does nothing: on Wayland programs repeat held keys themselves.
func (h *heldInput) repeat() {}

func inject(m Monitor, e InputEvent, h *heldInput) {
	inputMu.Lock()
	defer inputMu.Unlock()
	d := device()
	if d == nil {
		return
	}
	b := e.B & 1
	with := func(f func()) {
		var on []uint16
		for _, n := range e.M {
			if c := linuxKeys[n]; modBits[c] != 0 && len(on) < 4 {
				d.key(c, true)
				on = append(on, c)
			}
		}
		f()
		for i := len(on) - 1; i >= 0; i-- {
			d.key(on[i], false)
		}
	}
	switch e.T {
	case "move":
		d.moveTo(m, e.X, e.Y)
	case "click":
		d.moveTo(m, e.X, e.Y)
		with(func() { d.button(b, true); d.button(b, false) })
	case "down":
		d.moveTo(m, e.X, e.Y)
		d.button(b, true)
		h.buttons[b] = true
	case "up":
		if h.buttons[b] {
			d.button(b, false)
			h.buttons[b] = false
		}
	case "press":
		h.down(d, e.S)
	case "lift":
		h.up(d, e.S)
	case "wheel":
		d.wheel(0, &d.dy, -e.DY)
		d.wheel(1, &d.dx, e.DX)
	case "key":
		if c := linuxKeys[e.S]; c != 0 {
			with(func() { d.press(c) })
		}
	case "text":
		d.text([]rune(e.S), with, len(e.M) > 0)
	}
}

func (d *inputDevice) text(rs []rune, with func(func()), combo bool) {
	rs = rs[:min(len(rs), 5000)]
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		if r == '\n' || r == '\t' {
			c := uint16(28)
			if r == '\t' {
				c = 15
			}
			with(func() { d.press(c) })
			continue
		}
		if r < 32 {
			continue
		}
		if r >= 'A' && r <= 'Z' && !combo {
			d.key(42, true)
			d.press(linuxKeys[string(r)])
			d.key(42, false)
			continue
		}
		if k, ok := keyFor(string(r)); ok {
			with(func() {
				if k.shift {
					d.key(42, true)
				}
				d.press(k.code)
				if k.shift {
					d.key(42, false)
				}
			})
			continue
		}
		j := i
		for j < len(rs) && j-i < 100 && rs[j] >= 128 {
			j++
		}
		d.typeOther(rs[i:j])
		i = j - 1
	}
}

// ---- the label that shows that the PC is being controlled

type sign struct {
	mu     sync.Mutex
	w      *wlConn
	closed bool
}

const signW, signH = 460, 34

func showSign(text string, click func()) *sign {
	s := &sign{}
	go s.run(text+"    \u00d7 Stop", click)
	return s
}

func (s *sign) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	if s.w != nil {
		s.w.close()
	}
}

func (s *sign) run(text string, click func()) {
	w, err := wlConnect()
	if err != nil {
		return
	}
	s.mu.Lock()
	s.w = w
	if s.closed {
		w.close()
	}
	s.mu.Unlock()
	comp, shm, seat := w.bind("wl_compositor", 4, nil), w.bind("wl_shm", 1, nil), w.bind("wl_seat", 1, nil)
	shell := w.bind("zwlr_layer_shell_v1", 1, nil)
	if comp == 0 || shm == 0 || shell == 0 {
		return
	}
	mem, err := newShmem(signW * signH * 4)
	if err != nil {
		return
	}
	defer mem.free()
	drawSign(mem.mem, text)
	pool, buf, surf := w.id(nil), w.id(nil), w.id(nil)
	w.send(shm, 0, pool, wlFD(mem.fd), signW*signH*4)
	w.send(pool, 0, buf, 0, signW, signH, signW*4, 0)
	w.send(comp, 0, surf)
	ready := make(chan uint32, 4)
	var layer uint32
	layer = w.id(func(op uint16, m *wlMsg) {
		if op == 0 {
			ready <- m.u32()
		} else {
			w.close()
		}
	})
	const overlay, bottom = 3, 2
	w.send(shell, 0, layer, surf, uint32(0), uint32(overlay), "drivebridge")
	w.send(layer, 0, signW, signH)
	w.send(layer, 1, uint32(bottom))
	w.send(layer, 3, 0, 0, 8, 0)
	w.send(surf, 6)
	if seat != 0 {
		pointer := w.id(func(op uint16, m *wlMsg) {
			if op == 3 {
				m.u32()
				m.u32()
				m.u32()
				if m.u32() == 0 { // released
					go click()
				}
			}
		})
		w.send(seat, 0, pointer)
	}
	for {
		select {
		case serial := <-ready:
			w.send(layer, 6, serial)
			w.send(surf, 1, buf, 0, 0)
			w.send(surf, 2, 0, 0, signW, signH)
			w.send(surf, 6)
		case <-w.dead:
			return
		}
	}
}

func drawSign(dst []byte, text string) {
	img := image.NewRGBA(image.Rect(0, 0, signW, signH))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = 0x0B, 0x6E, 0x6E, 255
	}
	if f, err := opentype.Parse(gobold.TTF); err == nil {
		if face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: 15, DPI: 72, Hinting: font.HintingFull}); err == nil {
			d := font.Drawer{Dst: img, Src: image.NewUniform(color.White), Face: face}
			d.Dot = fixed.Point26_6{X: (fixed.I(signW) - d.MeasureString(text)) / 2, Y: fixed.I(22)}
			d.DrawString(text)
		}
	}
	for i := 0; i < len(img.Pix); i += 4 {
		dst[i], dst[i+1], dst[i+2], dst[i+3] = img.Pix[i+2], img.Pix[i+1], img.Pix[i], 255
	}
}
