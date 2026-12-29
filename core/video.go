package main

import (
	"bytes"
	"encoding/binary"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// The screen as video. Each packet starts with
//
//	u32 length of what follows, u32 number, u8 kind, u16 width, u16 height
//
// The phone confirms every packet once it is on its screen. That tells us how
// far behind it is, so that pictures are skipped instead of piling up.

const (
	packetPicture = 0
	packetKey     = 1 // a picture that needs no earlier ones
	packetMessage = 2 // text to show instead of the screen
	packetAlive   = 3
)

const (
	maxBehind   = 7 // pictures on their way, about a tenth of a second
	minBitrate  = 2_000_000
	maxBitrate  = 18_000_000
	sharpenFor  = 20 // unchanged pictures to send, while the encoder adds detail
	maxVideoDim = 1920
)

type stream struct {
	mu    sync.Mutex
	acked uint32
	sent  uint32
}

func (s *stream) behind() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return int(s.sent - s.acked)
}

func (v *viewer) confirm(n uint32) {
	v.inputMu.Lock()
	s := v.stream
	v.inputMu.Unlock()
	if s == nil {
		return
	}
	s.mu.Lock()
	if n > s.acked && n <= s.sent {
		s.acked = n
	}
	s.mu.Unlock()
}

// play sends the screen until the phone goes away, another stream replaces
// this one, or control ends.
func (v *viewer) play(w http.ResponseWriter, gone <-chan struct{}, mon int) {
	s := &stream{}
	v.inputMu.Lock()
	if v.ended {
		v.inputMu.Unlock()
		reply(w, nil, errControlOff)
		return
	}
	v.stream = s
	v.inputMu.Unlock()
	mine := func() bool {
		v.inputMu.Lock()
		defer v.inputMu.Unlock()
		return !v.ended && v.stream == s
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	rc := http.NewResponseController(w)
	send := func(kind byte, pw, ph int, data []byte) bool {
		s.mu.Lock()
		s.sent++
		n := s.sent
		s.mu.Unlock()
		o := binary.BigEndian
		b := make([]byte, 0, 13+len(data))
		b = o.AppendUint32(b, uint32(9+len(data)))
		b = o.AppendUint32(b, n)
		b = append(b, kind)
		b = o.AppendUint16(b, uint16(pw))
		b = o.AppendUint16(b, uint16(ph))
		if _, err := w.Write(append(b, data...)); err != nil {
			return false
		}
		return rc.Flush() == nil
	}

	pictures := make(chan picture, 1)
	spare := make(chan []byte, 3)
	stop := make(chan struct{})
	var done sync.WaitGroup
	done.Add(1)
	go func() {
		defer done.Done()
		captureLoop(mon, pictures, spare, stop)
	}()
	defer done.Wait()
	defer close(stop)

	leave := comThread()
	defer leave()
	var enc *encoder
	defer func() {
		if enc != nil {
			enc.close()
		}
	}()
	var prev []byte
	var ew, eh, still int
	bitrate := 10_000_000
	key := true
	lastSent, lastTune, lastFull := time.Now(), time.Now(), time.Now()
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		var p picture
		select {
		case <-gone:
			return
		case p = <-pictures:
		case <-tick.C:
		}
		if !mine() {
			return
		}
		if p.pix == nil && p.err == nil {
			if time.Since(lastSent) > time.Second && s.behind() < maxBehind {
				if !send(packetAlive, 0, 0, nil) {
					return
				}
				lastSent = time.Now()
			}
			continue
		}
		if p.err != nil {
			if !send(packetMessage, 0, 0, []byte(p.err.Error())) {
				return
			}
			lastSent, key, prev = time.Now(), true, nil
			continue
		}
		if s.behind() >= maxBehind {
			// The network cannot keep up: ask for smaller pictures.
			if time.Since(lastFull) > 250*time.Millisecond {
				lastFull = time.Now()
				bitrate = max(minBitrate, bitrate*3/4)
				if enc != nil {
					enc.setBitrate(bitrate)
				}
			}
			recycle(spare, p.pix)
			continue
		}
		if p.w == ew && p.h == eh && prev != nil && bytes.Equal(prev, p.pix) {
			if still++; still > sharpenFor && !key {
				recycle(spare, p.pix)
				continue
			}
		} else {
			still = 0
		}
		if enc == nil || p.w != ew || p.h != eh {
			if enc != nil {
				enc.close()
			}
			var err error
			if enc, err = newEncoder(p.w, p.h, bitrate); err != nil {
				enc = nil
				send(packetMessage, 0, 0, []byte(errNoVideo.Error()))
				return
			}
			ew, eh, key = p.w, p.h, true
		}
		if time.Since(lastFull) > 2*time.Second && time.Since(lastTune) > time.Second && bitrate < maxBitrate {
			lastTune = time.Now()
			bitrate = min(maxBitrate, bitrate*11/10)
			enc.setBitrate(bitrate)
		}
		b, err := enc.encode(p.pix, key)
		if err != nil {
			enc.close()
			enc = nil
			continue
		}
		recycle(spare, prev)
		prev = p.pix
		if len(b) == 0 {
			continue
		}
		kind := byte(packetPicture)
		if key {
			kind, key = packetKey, false
		}
		if !send(kind, ew, eh, b) {
			return
		}
		lastSent = time.Now()
	}
}

type picture struct {
	pix  []byte
	w, h int
	err  error
}

func recycle(spare chan []byte, b []byte) {
	if b == nil {
		return
	}
	select {
	case spare <- b:
	default:
	}
}

// captureLoop takes pictures while the previous one is being compressed and
// always offers the newest.
func captureLoop(mon int, out chan picture, spare chan []byte, stop chan struct{}) {
	g := grabber{limit: maxVideoDim}
	defer g.free()
	next := time.Now()
	for {
		select {
		case <-stop:
			return
		case <-time.After(time.Until(next)):
		}
		next = next.Add(time.Second / videoRate)
		if now := time.Now(); next.Before(now) {
			next = now
		}
		var p picture
		mons := monitors()
		if len(mons) == 0 {
			p.err = errNoScreen
		} else {
			if mon < 0 || mon >= len(mons) {
				mon = 0
			}
			var pix []byte
			if pix, p.w, p.h, p.err = g.grab(mons[mon]); p.err == nil {
				select {
				case p.pix = <-spare:
				default:
				}
				if len(p.pix) != len(pix) {
					p.pix = make([]byte, len(pix))
				}
				copy(p.pix, pix)
			}
		}
		if p.err != nil {
			next = time.Now().Add(time.Second)
		}
		select {
		case old := <-out:
			recycle(spare, old.pix)
		default:
		}
		select {
		case out <- p:
		case <-stop:
			return
		}
	}
}

func (c *Core) videoRoutes(m *http.ServeMux, l *Link) {
	m.HandleFunc("GET /screen/video", func(w http.ResponseWriter, r *http.Request) {
		v, err := c.view(l)
		if err != nil {
			reply(w, nil, err)
			return
		}
		mon, _ := strconv.Atoi(r.FormValue("m"))
		v.play(w, r.Context().Done(), mon)
	})
	m.HandleFunc("GET /screen/seen", func(w http.ResponseWriter, r *http.Request) {
		v, err := c.view(l)
		if err == nil {
			n, _ := strconv.ParseUint(r.FormValue("n"), 10, 32)
			v.confirm(uint32(n))
		}
		reply(w, true, err)
	})
}
