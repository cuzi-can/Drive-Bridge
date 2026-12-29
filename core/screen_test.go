package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/jpeg"
	"testing"
)

func TestChangedParts(t *testing.T) {
	const w, h = 300, 200
	old, cur := make([]byte, w*h*4), make([]byte, w*h*4)
	if p := changedParts(old, cur, w, h, false); len(p) != 0 {
		t.Fatal(p)
	}
	if p := changedParts(old, cur, w, h, true); len(p) != 2 || p[0] != image.Rect(0, 0, 300, 128) || p[1] != image.Rect(0, 128, 300, 200) {
		t.Fatal(p)
	}
	at := (150*w + 290) * 4 // one red pixel in the last, smaller tile
	cur[at+2] = 255
	p := changedParts(old, cur, w, h, false)
	if len(p) != 1 || p[0] != image.Rect(256, 128, 300, 200) || !bytes.Equal(old, cur) {
		t.Fatal(p)
	}
	b, err := packFrame(7, old, w, h, p)
	if err != nil || binary.BigEndian.Uint32(b) != 7 || binary.BigEndian.Uint16(b[8:]) != 1 {
		t.Fatal(b[:10], err)
	}
	m, err := jpeg.Decode(bytes.NewReader(b[22:]))
	if err != nil || m.Bounds().Dx() != 44 || m.Bounds().Dy() != 72 {
		t.Fatal(m, err)
	}
	if r, _, bl, _ := m.At(290-256, 150-128).RGBA(); r <= bl {
		t.Fatal("red and blue are swapped")
	}
}

func TestControlIsOffByDefault(t *testing.T) {
	l := &Link{id: "x"}
	c := &Core{trusted: map[string]Trusted{"x": {Name: "phone"}}, link: l}
	if v, err := c.view(l); v != nil || err == nil {
		t.Fatal("a paired device may not control the PC until it is allowed")
	}
}
