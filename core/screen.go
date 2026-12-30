package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// Screen control lets a paired phone see this PC's screen and use its mouse and
// keyboard. It is off until somebody switches it on at the PC, separately for
// each paired device. The phone asks for one picture at a time and gets only
// the parts that changed, so a slow network lowers the rate, not the freshness.

type Monitor struct {
	X, Y, W, H int
}

type InputEvent struct {
	T  string   `json:"t"` // move click down up wheel key text press lift hold
	X  float64  `json:"x"` // 0 to 1 across the monitor
	Y  float64  `json:"y"`
	B  int      `json:"b"` // 0 left, 1 right
	DX int      `json:"dx"`
	DY int      `json:"dy"`
	S  string   `json:"s"` // key name or text
	M  []string `json:"m"` // keys held meanwhile: Ctrl Alt Win
}

type screenInfo struct {
	Supported bool      `json:"supported"`
	Allowed   bool      `json:"allowed"`
	Monitors  []Monitor `json:"monitors"`
	Video     bool      `json:"video"`
}

// viewer is a phone that is using this PC's screen right now.
type viewer struct {
	link *Link
	last time.Time
	sign *sign

	inputMu sync.Mutex
	ended   bool
	held    heldInput
	stream  *stream
	lastIn  time.Time

	frameMu sync.Mutex
	grab    grabber
	seq     uint32
	mon     int
	w, h    int
	prev    []byte // what the phone has, BGRA
}

const viewerTimeout = 6 * time.Second

// heldTimeout is how long a key stays down without a word from the phone, which
// normally says every half second that the finger is still there.
const heldTimeout = 1500 * time.Millisecond

// heldKey is a key by its code, with Shift if the character needs it.
type heldKey struct {
	code  uint16
	shift bool
}

// heldInput is what the phone is keeping pressed.
type heldInput struct {
	buttons [2]bool
	keys    map[string]heldKey
	last    string // the newest key: as on a real keyboard, only that one repeats
	since   time.Time
}

func (h *heldInput) empty() bool { return h.buttons == [2]bool{} && len(h.keys) == 0 }

var errControlOff = errors.New("control is switched off on the PC")
var errNoScreen = errors.New("this PC has no screen switched on")

// view returns the current viewer, starting one if l is allowed to.
func (c *Core) view(l *Link) (*viewer, error) {
	c.mu.Lock()
	if l.away {
		c.mu.Unlock()
		return nil, errors.New("the PC can only be controlled on the same network")
	}
	if c.link != l || !screenSupported() || !c.trusted[l.id].Control {
		c.mu.Unlock()
		return nil, errControlOff
	}
	v := c.viewer
	fresh := v == nil
	if fresh {
		v = &viewer{link: l}
		v.sign = showSign(l.name+" is controlling this PC", func() { c.allowControl(l.id, false) })
		c.viewer = v
		go c.watchViewer(v)
		go v.repeatKeys()
	}
	v.last = time.Now()
	c.mu.Unlock()
	if fresh {
		c.changed()
	}
	return v, nil
}

func (c *Core) watchViewer(v *viewer) {
	for range time.Tick(300 * time.Millisecond) {
		c.mu.Lock()
		over := c.viewer != v || c.link != v.link || time.Since(v.last) > viewerTimeout || !c.trusted[v.link.id].Control
		if over && c.viewer == v {
			c.viewer = nil
		}
		c.mu.Unlock()
		v.inputMu.Lock()
		if !v.held.empty() && time.Since(v.lastIn) > heldTimeout {
			v.held.release() // the phone has gone quiet with something held down
		}
		v.inputMu.Unlock()
		if over {
			v.end()
			c.changed()
			return
		}
	}
}

// end lets go of everything, so that no mouse button stays pressed.
func (v *viewer) end() {
	v.inputMu.Lock()
	if !v.ended {
		v.ended = true
		v.held.release()
		v.sign.close()
	}
	v.inputMu.Unlock()
	v.frameMu.Lock()
	v.grab.free()
	v.prev = nil
	v.frameMu.Unlock()
}

// repeatKeys does what the keyboard itself does on a PC: a key that is held
// down is sent again and again after a short wait.
func (v *viewer) repeatKeys() {
	for range time.Tick(33 * time.Millisecond) {
		v.inputMu.Lock()
		if v.ended {
			v.inputMu.Unlock()
			return
		}
		if h := &v.held; h.last != "" && time.Since(h.since) > 500*time.Millisecond {
			h.repeat()
		}
		v.inputMu.Unlock()
	}
}

// stopViewing ends the current session, if any, at once.
func (c *Core) stopViewing(l *Link) {
	c.mu.Lock()
	v := c.viewer
	if v == nil || l != nil && v.link != l {
		c.mu.Unlock()
		return
	}
	c.viewer = nil
	c.mu.Unlock()
	v.end()
	c.changed()
}

// allowControl is only reachable from this PC's own window and the sign.
func (c *Core) allowControl(id string, on bool) {
	c.mu.Lock()
	t, ok := c.trusted[id]
	if ok && t.Control != (on && screenSupported()) {
		t.Control = on && screenSupported()
		c.trusted[id] = t
		c.saveTrusted()
	}
	c.mu.Unlock()
	if !on {
		c.stopViewing(nil)
	}
	c.changed()
}

func (c *Core) screenRoutes(m *http.ServeMux, l *Link) {
	c.videoRoutes(m, l)
	m.HandleFunc("GET /screen", func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		in := screenInfo{Supported: screenSupported(), Allowed: c.trusted[l.id].Control}
		c.mu.Unlock()
		if in.Allowed {
			in.Monitors, in.Video = monitors(), hasVideo()
		}
		reply(w, in, nil)
	})
	m.HandleFunc("GET /screen/frame", func(w http.ResponseWriter, r *http.Request) {
		v, err := c.view(l)
		if err != nil {
			reply(w, nil, err)
			return
		}
		mon, _ := strconv.Atoi(r.FormValue("m"))
		seq, _ := strconv.ParseUint(r.FormValue("seq"), 10, 32)
		b, err := v.frame(r.Context().Done(), mon, uint32(seq))
		if err != nil {
			reply(w, nil, err)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", strconv.Itoa(len(b)))
		w.Write(b)
	})
	m.HandleFunc("POST /screen/input", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			M  int          `json:"m"`
			Ev []InputEvent `json:"ev"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&q); err != nil {
			reply(w, nil, errors.New("bad request"))
			return
		}
		v, err := c.view(l)
		if err != nil {
			reply(w, nil, err)
			return
		}
		mons := monitors()
		if q.M < 0 || q.M >= len(mons) {
			reply(w, nil, errors.New("that monitor is no longer connected"))
			return
		}
		v.inputMu.Lock()
		if v.ended {
			err = errControlOff
		} else {
			v.lastIn = time.Now()
			for _, e := range q.Ev {
				inject(mons[q.M], e, &v.held)
			}
		}
		v.inputMu.Unlock()
		reply(w, true, err)
	})
	m.HandleFunc("POST /screen/stop", func(w http.ResponseWriter, r *http.Request) {
		c.stopViewing(l)
		reply(w, true, nil)
	})
}

const tileSize = 128

// frame waits up to a second for the screen to differ from what the phone has
// and returns the changed parts:
//
//	u32 number, u16 width, u16 height, u16 count, then for each part
//	u16 x, u16 y, u16 w, u16 h, u32 length, JPEG
func (v *viewer) frame(gone <-chan struct{}, mon int, have uint32) ([]byte, error) {
	v.frameMu.Lock()
	defer v.frameMu.Unlock()
	mons := monitors()
	if len(mons) == 0 {
		return nil, errNoScreen
	}
	if mon < 0 || mon >= len(mons) {
		mon = 0
	}
	start := time.Now()
	for {
		v.inputMu.Lock()
		ended := v.ended
		v.inputMu.Unlock()
		if ended {
			return nil, errControlOff
		}
		pix, w, h, err := v.grab.grab(mons[mon])
		if err != nil {
			return nil, err
		}
		all := have == 0 || have != v.seq || mon != v.mon || w != v.w || h != v.h || v.prev == nil
		if all {
			v.mon, v.w, v.h, v.prev = mon, w, h, make([]byte, len(pix))
		}
		parts := changedParts(v.prev, pix, w, h, all)
		if len(parts) > 0 {
			v.seq++
			if v.seq == 0 {
				v.seq = 1
			}
			return packFrame(v.seq, v.prev, w, h, parts)
		}
		waited := time.Since(start)
		if waited > time.Second {
			return packFrame(v.seq, nil, w, h, nil)
		}
		pause := 8 * time.Millisecond
		if waited > 300*time.Millisecond {
			pause = 30 * time.Millisecond
		}
		select {
		case <-gone:
			return nil, errors.New("cancelled")
		case <-time.After(pause):
		}
	}
}

// changedParts compares two pictures tile by tile, copies what differs into
// old, and returns it with neighbouring tiles joined.
func changedParts(old, cur []byte, w, h int, all bool) []image.Rectangle {
	var out []image.Rectangle
	for y := 0; y < h; y += tileSize {
		y2 := min(y+tileSize, h)
		run := -1
		for x := 0; ; x += tileSize {
			dirty := false
			if x < w {
				x2 := min(x+tileSize, w)
				for r := y; r < y2; r++ {
					a, b := (r*w+x)*4, (r*w+x2)*4
					if dirty || all || !bytes.Equal(old[a:b], cur[a:b]) {
						dirty = true
						copy(old[a:b], cur[a:b])
					}
				}
			}
			if dirty && run < 0 {
				run = x
			}
			if !dirty && run >= 0 {
				out = append(out, image.Rect(run, y, min(x, w), y2))
				run = -1
			}
			if x >= w {
				break
			}
		}
	}
	return out
}

func packFrame(seq uint32, pix []byte, w, h int, parts []image.Rectangle) ([]byte, error) {
	enc := make([][]byte, len(parts))
	errs := make([]error, len(parts))
	var wg sync.WaitGroup
	for i, r := range parts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
			for y := 0; y < r.Dy(); y++ {
				s := pix[((r.Min.Y+y)*w+r.Min.X)*4:][:r.Dx()*4]
				d := m.Pix[y*m.Stride:][:len(s)]
				for k := 0; k+3 < len(s); k += 4 {
					d[k], d[k+1], d[k+2], d[k+3] = s[k+2], s[k+1], s[k], 255
				}
			}
			var b bytes.Buffer
			errs[i] = jpeg.Encode(&b, m, &jpeg.Options{Quality: 78})
			enc[i] = b.Bytes()
		}()
	}
	wg.Wait()
	o := binary.BigEndian
	b := o.AppendUint32(nil, seq)
	b = o.AppendUint16(b, uint16(w))
	b = o.AppendUint16(b, uint16(h))
	b = o.AppendUint16(b, uint16(len(parts)))
	for i, r := range parts {
		if errs[i] != nil {
			return nil, errs[i]
		}
		for _, n := range []int{r.Min.X, r.Min.Y, r.Dx(), r.Dy()} {
			b = o.AppendUint16(b, uint16(n))
		}
		b = o.AppendUint32(b, uint32(len(enc[i])))
		b = append(b, enc[i]...)
	}
	return b, nil
}
