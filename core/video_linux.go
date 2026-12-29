//go:build linux && !android

package main

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"time"
)

// H.264 through ffmpeg. Pictures go in as raw pixels. FLV comes out, a format in
// which every compressed picture says how long it is, so none has to wait for
// the next one before it can be sent. Options that should lower the delay further,
// such as nobuffer, make ffmpeg hold every picture back until the next one.

const videoRate = 60

var errNoVideo = errors.New("ffmpeg is needed to send the screen as video")

var (
	videoOnce sync.Once
	videoOK   bool
)

// hasVideo tries it once, as an ffmpeg can be installed without this encoder.
func hasVideo() bool {
	videoOnce.Do(func() {
		e := &encoder{w: 64, h: 64, rate: minBitrate}
		b, err := e.encode(make([]byte, 64*64*4), true)
		e.close()
		videoOK = err == nil && len(b) > 0
	})
	return videoOK
}

func comThread() func() { return func() {} }

type encoder struct {
	w, h, rate int
	cmd        *exec.Cmd
	in         io.WriteCloser
	out        chan []byte
	n          int
}

func newEncoder(w, h, bitrate int) (*encoder, error) {
	if !hasVideo() {
		return nil, errNoVideo
	}
	e := &encoder{w: w, h: h, rate: bitrate}
	if err := e.start(); err != nil {
		return nil, err
	}
	return e, nil
}

func (e *encoder) start() error {
	rate := fmt.Sprint(e.rate)
	e.cmd = exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-nostdin",
		"-f", "rawvideo", "-pix_fmt", "bgra", "-video_size", fmt.Sprintf("%dx%d", e.w, e.h), "-framerate", fmt.Sprint(videoRate), "-i", "pipe:0",
		"-an", "-fps_mode", "passthrough", "-vf", "scale=out_color_matrix=bt709:out_range=tv,format=yuv420p",
		"-c:v", "libx264", "-preset", "ultrafast", "-tune", "zerolatency", "-profile:v", "main", "-bf", "0", "-g", "3600",
		"-b:v", rate, "-maxrate", rate, "-bufsize", fmt.Sprint(e.rate/8),
		"-colorspace", "bt709", "-color_primaries", "bt709", "-color_trc", "bt709", "-color_range", "tv",
		"-flush_packets", "1", "-f", "flv", "pipe:1")
	in, err := e.cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := e.cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := e.cmd.Start(); err != nil {
		return errNoVideo
	}
	e.in, e.n, e.out = in, 0, make(chan []byte, 64)
	go readFLV(bufio.NewReaderSize(out, 1<<20), e.out)
	return nil
}

// readFLV unpacks the pictures and puts them into the form that decoders on
// phones expect. It closes the channel at the end.
func readFLV(r *bufio.Reader, out chan<- []byte) {
	defer close(out)
	if _, err := r.Discard(9 + 4); err != nil {
		return
	}
	var setup []byte
	start := []byte{0, 0, 0, 1}
	for {
		var h [11]byte
		if _, err := io.ReadFull(r, h[:]); err != nil {
			return
		}
		b := make([]byte, int(h[1])<<16|int(h[2])<<8|int(h[3]))
		if _, err := io.ReadFull(r, b); err != nil {
			return
		}
		if _, err := r.Discard(4); err != nil {
			return
		}
		if h[0] != 9 || len(b) < 5 || b[0]&15 != 7 {
			continue
		}
		kind, body := b[1], b[5:]
		if kind == 0 { // how to decode: two lists of parameter sets
			setup = nil
			if len(body) < 7 {
				return
			}
			p := body[5:]
			for list := 0; list < 2 && len(p) > 0; list++ {
				n := int(p[0])
				if list == 0 {
					n &= 31
				}
				p = p[1:]
				for ; n > 0 && len(p) >= 2; n-- {
					l := int(binary.BigEndian.Uint16(p))
					if len(p) < 2+l {
						return
					}
					setup = append(append(setup, start...), p[2:2+l]...)
					p = p[2+l:]
				}
			}
			continue
		}
		if kind != 1 {
			continue
		}
		var pic []byte
		if b[0]>>4 == 1 {
			pic = append(pic, setup...)
		}
		for len(body) >= 4 {
			l := int(binary.BigEndian.Uint32(body))
			if l < 0 || len(body) < 4+l {
				break
			}
			pic = append(append(pic, start...), body[4:4+l]...)
			body = body[4+l:]
		}
		out <- pic
	}
}

func (e *encoder) close() {
	if e.cmd == nil {
		return
	}
	e.in.Close()
	e.cmd.Process.Kill()
	go func(c *exec.Cmd, out chan []byte) {
		for range out {
		}
		c.Wait()
	}(e.cmd, e.out)
	e.cmd = nil
}

// setBitrate starts ffmpeg again, as it cannot change the rate while running, so
// it ignores small steps.
func (e *encoder) setBitrate(b int) {
	if b*10 > e.rate*7 && b*2 < e.rate*3 {
		return
	}
	e.rate = b
	e.close()
}

func (e *encoder) encode(pix []byte, key bool) ([]byte, error) {
	if e.cmd == nil || key && e.n > 0 {
		e.close()
		if err := e.start(); err != nil {
			return nil, err
		}
	}
	if _, err := e.in.Write(pix); err != nil {
		return nil, errors.New("the video encoder stopped")
	}
	e.n++
	wait := 100 * time.Millisecond
	if e.n == 1 {
		wait = 3 * time.Second
	}
	select {
	case b, ok := <-e.out:
		if !ok {
			return nil, errors.New("the video encoder stopped")
		}
		return b, nil
	case <-time.After(wait):
		return nil, nil
	}
}
