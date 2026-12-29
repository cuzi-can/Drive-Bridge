package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
)

// photo returns a JPEG, red on its left half, tagged with an EXIF orientation.
func photo(orient uint16) []byte {
	m := image.NewRGBA(image.Rect(0, 0, 400, 200))
	for y := 0; y < 200; y++ {
		for x := 0; x < 400; x++ {
			c := color.RGBA{0, 0, 255, 255}
			if x < 200 {
				c = color.RGBA{255, 0, 0, 255}
			}
			m.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	jpeg.Encode(&b, m, nil)
	t := []byte("Exif\x00\x00MM\x00\x2a\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01")
	t = binary.BigEndian.AppendUint16(t, orient)
	t = append(t, 0, 0, 0, 0, 0, 0)
	h := binary.BigEndian.AppendUint16([]byte{0xff, 0xd8, 0xff, 0xe1}, uint16(len(t)+2))
	return append(append(h, t...), b.Bytes()[2:]...)
}

func TestThumbnail(t *testing.T) {
	d := t.TempDir()
	setRoots([]Root{{Path: d}})
	defer setRoots(nil)
	for orient, want := range map[uint16][3]int{1: {160, 80, 10}, 3: {160, 80, 150}, 6: {80, 160, 40}} {
		p := filepath.Join(d, "a.jpg")
		os.WriteFile(p, photo(orient), 0o600)
		b, err := thumbBytes(p)
		if err != nil {
			t.Fatal(err)
		}
		m, _, _ := image.Decode(bytes.NewReader(b))
		if m.Bounds().Dx() != want[0] || m.Bounds().Dy() != want[1] {
			t.Fatal(orient, m.Bounds())
		}
		y := 40
		if orient == 6 {
			y = 10 // the left side ends up on top
		}
		if r, _, bl, _ := m.At(want[2], y).RGBA(); r < bl {
			t.Fatal("wrong orientation", orient)
		}
	}
}

func FuzzExif(f *testing.F) {
	f.Add(photo(6))
	f.Fuzz(func(t *testing.T, b []byte) { exifInfo(b) })
}
