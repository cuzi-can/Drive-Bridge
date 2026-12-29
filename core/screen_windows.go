package main

import (
	"errors"
	"runtime"
	"strconv"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

func screenSupported() bool { return true }

var (
	gdi32                   = windows.NewLazySystemDLL("gdi32.dll")
	bitBlt                  = gdi32.NewProc("BitBlt")
	stretchBlt              = gdi32.NewProc("StretchBlt")
	setStretchBltMode       = gdi32.NewProc("SetStretchBltMode")
	createCompatibleDC      = gdi32.NewProc("CreateCompatibleDC")
	createDIBSection        = gdi32.NewProc("CreateDIBSection")
	createFont              = gdi32.NewProc("CreateFontW")
	createSolidBrush        = gdi32.NewProc("CreateSolidBrush")
	selectObject            = gdi32.NewProc("SelectObject")
	deleteObject            = gdi32.NewProc("DeleteObject")
	deleteDC                = gdi32.NewProc("DeleteDC")
	setBkMode               = gdi32.NewProc("SetBkMode")
	setTextColor            = gdi32.NewProc("SetTextColor")
	getDC                   = user32.NewProc("GetDC")
	releaseDC               = user32.NewProc("ReleaseDC")
	enumDisplayMonitors     = user32.NewProc("EnumDisplayMonitors")
	getMonitorInfo          = user32.NewProc("GetMonitorInfoW")
	getSystemMetrics        = user32.NewProc("GetSystemMetrics")
	getCursorInfo           = user32.NewProc("GetCursorInfo")
	getIconInfo             = user32.NewProc("GetIconInfo")
	drawIconEx              = user32.NewProc("DrawIconEx")
	sendInput               = user32.NewProc("SendInput")
	vkKeyScan               = user32.NewProc("VkKeyScanW")
	mapVirtualKey           = user32.NewProc("MapVirtualKeyW")
	openInputDesktop        = user32.NewProc("OpenInputDesktop")
	closeDesktop            = user32.NewProc("CloseDesktop")
	registerClassEx         = user32.NewProc("RegisterClassExW")
	createWindowEx          = user32.NewProc("CreateWindowExW")
	defWindowProc           = user32.NewProc("DefWindowProcW")
	destroyWindow           = user32.NewProc("DestroyWindow")
	postQuitMessage         = user32.NewProc("PostQuitMessage")
	postMessage             = user32.NewProc("PostMessageW")
	getMessage              = user32.NewProc("GetMessageW")
	dispatchMessage         = user32.NewProc("DispatchMessageW")
	beginPaint              = user32.NewProc("BeginPaint")
	endPaint                = user32.NewProc("EndPaint")
	getClientRect           = user32.NewProc("GetClientRect")
	fillRect                = user32.NewProc("FillRect")
	drawText                = user32.NewProc("DrawTextW")
	loadCursor              = user32.NewProc("LoadCursorW")
	getDpiForSystem         = user32.NewProc("GetDpiForSystem")
	setThreadExecutionState = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetThreadExecutionState")
)

type rect struct{ L, T, R, B int32 }
type point struct{ X, Y int32 }

type monitorInfo struct {
	size          uint32
	monitor, work rect
	flags         uint32
}

var (
	monMu   sync.Mutex
	monList []uintptr
	monCall = windows.NewCallback(func(h, _, _, _ uintptr) uintptr {
		monList = append(monList, h)
		return 1
	})
)

// monitors lists the screens, the main one first.
func monitors() []Monitor {
	monMu.Lock()
	defer monMu.Unlock()
	monList = nil
	enumDisplayMonitors.Call(0, 0, monCall, 0)
	var out []Monitor
	for _, h := range monList {
		mi := monitorInfo{size: uint32(unsafe.Sizeof(monitorInfo{}))}
		if r, _, _ := getMonitorInfo.Call(h, uintptr(unsafe.Pointer(&mi))); r == 0 {
			continue
		}
		m := Monitor{int(mi.monitor.L), int(mi.monitor.T), int(mi.monitor.R - mi.monitor.L), int(mi.monitor.B - mi.monitor.T)}
		if m.W < 1 || m.H < 1 {
			continue
		}
		if mi.flags&1 != 0 {
			out = append([]Monitor{m}, out...)
		} else {
			out = append(out, m)
		}
	}
	return out
}

// grabber copies the screen into memory it keeps between pictures.
type grabber struct {
	bmp   uintptr
	pix   []byte
	w, h  int
	limit int // longest side for video, which also needs even sizes
}

func (g *grabber) free() {
	if g.bmp != 0 {
		deleteObject.Call(g.bmp)
	}
	*g = grabber{limit: g.limit}
}

const maxPictureWidth = 2560

func (g *grabber) grab(m Monitor) ([]byte, int, int, error) {
	// Windows shows the lock screen and administrator prompts on a separate
	// desktop that ordinary programs can neither see nor touch.
	d, _, _ := openInputDesktop.Call(0, 0, 1)
	if d == 0 {
		return nil, 0, 0, errors.New("the PC is locked or is asking for administrator permission. Continue at the PC")
	}
	closeDesktop.Call(d)

	if g.limit > 0 {
		m.W, m.H = m.W&^1, m.H&^1
	}
	w, h := m.W, m.H
	if long := max(w, h); g.limit > 0 && long > g.limit {
		w, h = (w*g.limit/long)&^1, (h*g.limit/long)&^1
	} else if g.limit == 0 && w > maxPictureWidth {
		w, h = maxPictureWidth, m.H*maxPictureWidth/m.W
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	setThreadExecutionState.Call(0x1 | 0x2) // someone is watching: do not sleep yet
	screen, _, _ := getDC.Call(0)
	if screen == 0 {
		return nil, 0, 0, errors.New("the PC's screen is not available right now")
	}
	defer releaseDC.Call(0, screen)
	mem, _, _ := createCompatibleDC.Call(screen)
	if mem == 0 {
		return nil, 0, 0, errors.New("the PC's screen is not available right now")
	}
	defer deleteDC.Call(mem)
	if g.bmp == 0 || g.w != w || g.h != h {
		g.free()
		hdr := struct {
			size                   uint32
			w, h                   int32
			planes, bits           uint16
			comp, img              uint32
			xppm, yppm             int32
			used, important, extra uint32
		}{size: 40, w: int32(w), h: -int32(h), planes: 1, bits: 32}
		var p unsafe.Pointer
		b, _, _ := createDIBSection.Call(screen, uintptr(unsafe.Pointer(&hdr)), 0, uintptr(unsafe.Pointer(&p)), 0, 0)
		if b == 0 || p == nil {
			return nil, 0, 0, errors.New("the PC's screen is not available right now")
		}
		g.bmp, g.w, g.h, g.pix = b, w, h, unsafe.Slice((*byte)(p), w*h*4)
	}
	old, _, _ := selectObject.Call(mem, g.bmp)
	defer selectObject.Call(mem, old)
	const srcCopy = 0x00CC0020
	var ok uintptr
	if w == m.W {
		ok, _, _ = bitBlt.Call(mem, 0, 0, uintptr(w), uintptr(h), screen, uintptr(m.X), uintptr(m.Y), srcCopy)
	} else {
		setStretchBltMode.Call(mem, 4)
		ok, _, _ = stretchBlt.Call(mem, 0, 0, uintptr(w), uintptr(h), screen, uintptr(m.X), uintptr(m.Y), uintptr(m.W), uintptr(m.H), srcCopy)
	}
	if ok == 0 {
		return nil, 0, 0, errors.New("the PC's screen is not available right now")
	}
	drawCursor(mem, m, w)
	gdi32.NewProc("GdiFlush").Call()
	return g.pix, w, h, nil
}

func drawCursor(dc uintptr, m Monitor, w int) {
	ci := struct {
		size, flags uint32
		cursor      uintptr
		at          point
	}{}
	ci.size = uint32(unsafe.Sizeof(ci))
	if r, _, _ := getCursorInfo.Call(uintptr(unsafe.Pointer(&ci))); r == 0 || ci.flags != 1 {
		return
	}
	var ii struct {
		icon        int32
		hotX, hotY  uint32
		mask, color uintptr
	}
	if r, _, _ := getIconInfo.Call(ci.cursor, uintptr(unsafe.Pointer(&ii))); r == 0 {
		return
	}
	for _, b := range []uintptr{ii.mask, ii.color} {
		if b != 0 {
			deleteObject.Call(b)
		}
	}
	x := (int(ci.at.X)-m.X)*w/m.W - int(ii.hotX)
	y := (int(ci.at.Y)-m.Y)*w/m.W - int(ii.hotY)
	drawIconEx.Call(dc, uintptr(x), uintptr(y), ci.cursor, 0, 0, 0, 0, 3)
}

type mouseInput struct {
	kind  uint32
	_     uint32
	x, y  int32
	data  uint32
	flags uint32
	time  uint32
	extra uintptr
}

type keyInput struct {
	kind     uint32
	_        uint32
	vk, scan uint16
	flags    uint32
	time     uint32
	extra    uintptr
	_        [8]byte
}

const (
	mouseMove   = 0x0001
	mouseWheel  = 0x0800
	mouseHWheel = 0x1000
	mouseWhole  = 0x4000 // coordinates span all monitors
	mouseAbs    = 0x8000
	keyUp       = 0x0002
	keyUnicode  = 0x0004
)

var buttonDown, buttonUp = [2]uint32{0x0002, 0x0008}, [2]uint32{0x0004, 0x0010}

func mouse(flags uint32, x, y int32, data int) {
	in := mouseInput{x: x, y: y, data: uint32(int32(data)), flags: flags}
	sendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
}

func key(vk uint16, up bool) {
	in := keyInput{kind: 1, vk: vk}
	scan, _, _ := mapVirtualKey.Call(uintptr(vk), 0)
	in.scan = uint16(scan)
	if up {
		in.flags = keyUp
	}
	switch vk {
	case 0x21, 0x22, 0x23, 0x24, 0x25, 0x26, 0x27, 0x28, 0x2D, 0x2E, 0x5B: // arrows and their neighbours, the Windows key
		in.flags |= 1
	}
	sendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
}

func typeRune(r rune) {
	units := utf16.Encode([]rune{r})
	for _, up := range []uint32{0, keyUp} {
		for _, u := range units {
			in := keyInput{kind: 1, scan: u, flags: keyUnicode | up}
			sendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
		}
	}
}

var keyCodes = map[string]uint16{"Backspace": 8, "Tab": 9, "Enter": 13, "Esc": 27, "Left": 0x25, "Up": 0x26, "Right": 0x27, "Down": 0x28, "Win": 0x5B}
var modCodes = map[string]uint16{"Shift": 0x10, "Ctrl": 0x11, "Alt": 0x12, "Win": 0x5B}

// holdCodes are the keys of the PC-style keyboard, which can be held down. Games
// tell left and right Shift, Ctrl and Alt apart; these are the left ones.
var holdCodes = map[string]uint16{"Shift": 0xA0, "Ctrl": 0xA2, "Alt": 0xA4, "Space": 0x20, "Del": 0x2E, "Caps": 0x14,
	",": 0xBC, ".": 0xBE, "/": 0xBF, ";": 0xBA, "'": 0xDE, "-": 0xBD, "=": 0xBB, "[": 0xDB, "]": 0xDD, "\\": 0xDC, "`": 0xC0}

func init() {
	for k, vk := range keyCodes {
		holdCodes[k] = vk
	}
	for c := 'A'; c <= 'Z'; c++ {
		holdCodes[string(c)] = uint16(c)
	}
	for c := '0'; c <= '9'; c++ {
		holdCodes[string(c)] = uint16(c)
	}
	for i := 1; i <= 12; i++ {
		holdCodes["F"+strconv.Itoa(i)] = uint16(0x6F + i)
	}
}

// keyFor finds the key for a name, or for a character on this PC's own layout, so
// that games see a real key for symbols too.
func keyFor(k string) (heldKey, bool) {
	if vk := holdCodes[k]; vk != 0 {
		return heldKey{code: vk}, true
	}
	r := []rune(k)
	if len(r) != 1 || r[0] >= 0x10000 {
		return heldKey{}, false
	}
	v, _, _ := vkKeyScan.Call(uintptr(r[0]))
	if v&0xFF == 0xFF || v>>8&0xFF > 1 { // not on this layout, or it needs AltGr
		return heldKey{}, false
	}
	return heldKey{code: uint16(v & 0xFF), shift: v>>8&1 != 0}, true
}

// shifted reports whether something that is held needs Shift.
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

func (h *heldInput) press(k string) {
	if _, down := h.keys[k]; down || len(h.keys) > 15 {
		return
	}
	hk, ok := keyFor(k)
	if !ok {
		if r := []rune(k); len(r) == 1 && r[0] >= 32 {
			typeRune(r[0])
		}
		return
	}
	if hk.shift && !h.shifted() {
		key(holdCodes["Shift"], false)
	}
	if h.keys == nil {
		h.keys = map[string]heldKey{}
	}
	h.keys[k] = hk
	h.last, h.since = k, time.Now()
	key(hk.code, false)
}

func (h *heldInput) lift(k string) {
	hk, down := h.keys[k]
	if !down {
		return
	}
	delete(h.keys, k)
	if h.last == k {
		h.last = ""
	}
	if k != "Shift" || !h.shifted() {
		key(hk.code, true)
	}
	if hk.shift && !h.shifted() {
		key(holdCodes["Shift"], true)
	}
}

func (h *heldInput) repeat() { key(h.keys[h.last].code, false) }
func (h *heldInput) release() {
	for k := range h.keys {
		h.lift(k)
	}
	for b := range h.buttons {
		if h.buttons[b] {
			mouse(buttonUp[b], 0, 0, 0)
			h.buttons[b] = false
		}
	}
}

// with holds the named keys down while f runs.
func with(mods []string, f func()) {
	var down []uint16
	for _, m := range mods {
		if vk := modCodes[m]; vk != 0 && len(down) < 4 {
			key(vk, false)
			down = append(down, vk)
		}
	}
	f()
	for i := len(down) - 1; i >= 0; i-- {
		key(down[i], true)
	}
}

func press(vk uint16) { key(vk, false); key(vk, true) }

func metric(n uintptr) int {
	r, _, _ := getSystemMetrics.Call(n)
	return int(int32(r))
}

func moveTo(m Monitor, fx, fy float64) {
	at := func(f float64, start, size int) int {
		return start + max(0, min(size-1, int(max(0, min(1, f))*float64(size))))
	}
	vx, vy, vw, vh := metric(76), metric(77), metric(78), metric(79)
	if vw < 1 || vh < 1 {
		return
	}
	x := ((at(fx, m.X, m.W)-vx)*65536 + 32768) / vw
	y := ((at(fy, m.Y, m.H)-vy)*65536 + 32768) / vh
	mouse(mouseMove|mouseAbs|mouseWhole, int32(x), int32(y), 0)
}

func inject(m Monitor, e InputEvent, held *heldInput) {
	b := e.B & 1
	switch e.T {
	case "move":
		moveTo(m, e.X, e.Y)
	case "click":
		moveTo(m, e.X, e.Y)
		with(e.M, func() {
			mouse(buttonDown[b], 0, 0, 0)
			mouse(buttonUp[b], 0, 0, 0)
		})
	case "down":
		moveTo(m, e.X, e.Y)
		mouse(buttonDown[b], 0, 0, 0)
		held.buttons[b] = true
	case "up":
		if held.buttons[b] {
			mouse(buttonUp[b], 0, 0, 0)
			held.buttons[b] = false
		}
	case "press":
		held.press(e.S)
	case "lift":
		held.lift(e.S)
	case "wheel":
		if e.DY != 0 {
			mouse(mouseWheel, 0, 0, max(-6000, min(6000, e.DY)))
		}
		if e.DX != 0 {
			mouse(mouseHWheel, 0, 0, max(-6000, min(6000, e.DX)))
		}
	case "key":
		if vk := keyCodes[e.S]; vk != 0 {
			with(e.M, func() { press(vk) })
		}
	case "text":
		for i, r := range []rune(e.S) {
			if i >= 5000 {
				break
			}
			switch {
			case r == '\n':
				with(e.M, func() { press(13) })
			case r == '\t':
				with(e.M, func() { press(9) })
			case len(e.M) > 0 && r < 0x10000:
				// Shortcuts such as Ctrl+C need the real key, not a character.
				k, _, _ := vkKeyScan.Call(uintptr(r))
				if vk := uint16(k & 0xFF); vk != 0xFF {
					with(e.M, func() { press(vk) })
				}
			case r >= 32:
				typeRune(r)
			}
		}
	}
}

// sign is a small label that stays on top of everything while a phone controls
// this PC. Clicking it switches control off.
type sign struct {
	text  string
	click func()

	mu     sync.Mutex
	hwnd   uintptr
	closed bool
}

const wmClose = 0x10

var (
	signMu    sync.Mutex
	signs     = map[uintptr]*sign{}
	signClass uintptr
	signProc  = windows.NewCallback(signMessage)
)

func signMessage(hwnd, msg, wp, lp uintptr) uintptr {
	signMu.Lock()
	s := signs[hwnd]
	signMu.Unlock()
	switch msg {
	case 0x0F: // paint
		var ps [128]byte
		dc, _, _ := beginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps[0])))
		var r rect
		getClientRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
		brush, _, _ := createSolidBrush.Call(0x6E6E0B)
		fillRect.Call(dc, uintptr(unsafe.Pointer(&r)), brush)
		deleteObject.Call(brush)
		if s != nil {
			face, _ := syscall.UTF16PtrFromString("Segoe UI")
			size := int(r.B) * 45 / 100
			font, _, _ := createFont.Call(uintptr(-size), 0, 0, 0, 600, 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(face)))
			old, _, _ := selectObject.Call(dc, font)
			setBkMode.Call(dc, 1)
			setTextColor.Call(dc, 0xFFFFFF)
			t, _ := syscall.UTF16FromString(s.text)
			drawText.Call(dc, uintptr(unsafe.Pointer(&t[0])), ^uintptr(0), uintptr(unsafe.Pointer(&r)), 0x1|0x4|0x20|0x800|0x8000)
			selectObject.Call(dc, old)
			deleteObject.Call(font)
		}
		endPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps[0])))
		return 0
	case 0x21: // do not take the focus from the program being used
		return 3
	case 0x0202: // left button released
		if s != nil {
			go s.click()
		}
		return 0
	case wmClose:
		destroyWindow.Call(hwnd)
		return 0
	case 0x02: // destroyed
		postQuitMessage.Call(0)
		return 0
	}
	r, _, _ := defWindowProc.Call(hwnd, msg, wp, lp)
	return r
}

func showSign(text string, click func()) *sign {
	s := &sign{text: text + "    \u2715 Stop", click: click}
	go s.run()
	return s
}

func (s *sign) run() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	name, _ := syscall.UTF16PtrFromString("DriveBridgeSign")
	signMu.Lock()
	if signClass == 0 {
		hand, _, _ := loadCursor.Call(0, 32649)
		wc := struct {
			size, style               uint32
			proc                      uintptr
			clsExtra, wndExtra        int32
			inst, icon, cursor, brush uintptr
			menu                      *uint16
			class                     *uint16
			small                     uintptr
		}{proc: signProc, cursor: hand, class: name}
		wc.size = uint32(unsafe.Sizeof(wc))
		signClass, _, _ = registerClassEx.Call(uintptr(unsafe.Pointer(&wc)))
	}
	signMu.Unlock()
	dpi, _, _ := getDpiForSystem.Call()
	if dpi == 0 {
		dpi = 96
	}
	w, h := 460*int(dpi)/96, 34*int(dpi)/96
	area := rect{0, 0, int32(metric(0)), int32(metric(1))}
	monMu.Lock()
	monList = nil
	enumDisplayMonitors.Call(0, 0, monCall, 0)
	for _, m := range monList {
		mi := monitorInfo{size: uint32(unsafe.Sizeof(monitorInfo{}))}
		if r, _, _ := getMonitorInfo.Call(m, uintptr(unsafe.Pointer(&mi))); r != 0 && mi.flags&1 != 0 {
			area = mi.work
		}
	}
	monMu.Unlock()
	x, y := int(area.L)+(int(area.R-area.L)-w)/2, int(area.B)-h-8
	const topmost, toolWindow, noActivate, popup = 0x8, 0x80, 0x08000000, 0x80000000
	hwnd, _, _ := createWindowEx.Call(topmost|toolWindow|noActivate, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(name)),
		popup, uintptr(x), uintptr(y), uintptr(w), uintptr(h), 0, 0, 0, 0)
	if hwnd == 0 {
		return
	}
	signMu.Lock()
	signs[hwnd] = s
	signMu.Unlock()
	user32.NewProc("ShowWindow").Call(hwnd, 4) // visible, without taking the focus
	s.mu.Lock()
	s.hwnd = hwnd
	if s.closed {
		postMessage.Call(hwnd, wmClose, 0, 0)
	}
	s.mu.Unlock()
	var msg [64]byte
	for {
		if r, _, _ := getMessage.Call(uintptr(unsafe.Pointer(&msg[0])), 0, 0, 0); int32(r) <= 0 {
			break
		}
		dispatchMessage.Call(uintptr(unsafe.Pointer(&msg[0])))
	}
	signMu.Lock()
	delete(signs, hwnd)
	signMu.Unlock()
}

func (s *sign) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	if s.hwnd != 0 {
		postMessage.Call(s.hwnd, wmClose, 0, 0)
	}
}
