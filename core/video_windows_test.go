package main

import (
	"bytes"
	"runtime"
	"testing"
)

// grow makes the goroutine's stack move while the encoder is being used.
func grow(n int) byte {
	var b [4096]byte
	b[n] = byte(n)
	if n == 0 {
		return b[0]
	}
	return grow(n-1) + b[n]
}

func TestEncoder(t *testing.T) {
	for round := 0; round < 12; round++ {
		done := make(chan error)
		go func() {
			defer comThread()()
			const w, h = 640, 360
			e, err := newEncoder(w, h, 4_000_000)
			if err != nil {
				done <- err
				return
			}
			defer e.close()
			pix := make([]byte, w*h*4)
			for i := 0; i < 30; i++ {
				for k := range pix {
					pix[k] = byte(k*i + k>>9)
				}
				b, err := e.encode(pix, i == 0)
				if err != nil {
					done <- err
					return
				}
				if len(b) == 0 {
					t.Error("a picture was held back")
				}
				if i == 0 && !bytes.Contains(b, []byte{0, 0, 1, 0x67}) && !bytes.Contains(b, []byte{0, 0, 1, 0x27}) {
					t.Error("the first picture does not describe the video")
				}
				grow(20 * (i % 5))
				runtime.GC()
			}
			done <- nil
		}()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}
