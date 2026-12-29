package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"os"

	_ "image/gif"
	_ "image/png"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const thumbSize = 160

// Decoding a photo takes a lot of memory, so only two are handled at a time.
var thumbSlots = make(chan struct{}, 2)

// thumbnail returns a small JPEG of a picture. Camera photos carry one inside
// the file already, which avoids reading the whole picture.
func thumbnail(p string) ([]byte, error) {
	f, fi, err := openFile(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	thumbSlots <- struct{}{}
	defer func() { <-thumbSlots }()

	head := make([]byte, 128<<10)
	n, _ := io.ReadFull(f, head)
	turn, small := exifInfo(head[:n])
	var src image.Image
	if small != nil {
		src, _, _ = image.Decode(bytes.NewReader(small))
	}
	if src == nil {
		if src, err = decodeWhole(f, fi); err != nil {
			return nil, err
		}
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 1 || h < 1 {
		return nil, errors.New("empty picture")
	}
	if m := max(w, h); m > thumbSize {
		w, h = max(1, w*thumbSize/m), max(1, h*thumbSize/m)
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, b, draw.Over, nil)
	var out bytes.Buffer
	err = jpeg.Encode(&out, rotate(dst, turn), &jpeg.Options{Quality: 75})
	return out.Bytes(), err
}

func decodeWhole(f *os.File, fi os.FileInfo) (image.Image, error) {
	if fi.Size() > 60<<20 {
		return nil, errors.New("picture too large")
	}
	f.Seek(0, io.SeekStart)
	c, _, err := image.DecodeConfig(f)
	if err != nil {
		return nil, err
	}
	if c.Width < 1 || c.Height < 1 || c.Width > 60_000_000/c.Height {
		return nil, errors.New("picture too large")
	}
	f.Seek(0, io.SeekStart)
	img, _, err := image.Decode(f)
	return img, err
}

// exifInfo finds the orientation and the embedded preview of a JPEG.
func exifInfo(b []byte) (orient int, thumb []byte) {
	if len(b) < 4 || b[0] != 0xff || b[1] != 0xd8 {
		return 1, nil
	}
	for i := 2; i+4 <= len(b) && b[i] == 0xff; {
		size := int(binary.BigEndian.Uint16(b[i+2:]))
		if size < 2 || b[i+1] == 0xda {
			break
		}
		end := min(i+2+size, len(b))
		if seg := b[i+4 : max(end, i+4)]; b[i+1] == 0xe1 && bytes.HasPrefix(seg, []byte("Exif\x00\x00")) {
			return parseTIFF(seg[6:])
		}
		i += 2 + size
	}
	return 1, nil
}

func parseTIFF(t []byte) (orient int, thumb []byte) {
	orient = 1
	if len(t) < 8 {
		return
	}
	var o binary.ByteOrder = binary.BigEndian
	if t[0] == 'I' {
		o = binary.LittleEndian
	}
	var start, length uint64
	off := uint64(o.Uint32(t[4:]))
	for dir := 0; dir < 2 && off != 0 && off+2 <= uint64(len(t)); dir++ {
		n := uint64(o.Uint16(t[off:]))
		next := off + 2 + 12*n
		if next+4 > uint64(len(t)) {
			return
		}
		for i := uint64(0); i < n; i++ {
			e := t[off+2+12*i:]
			switch tag := o.Uint16(e); {
			case dir == 0 && tag == 0x112:
				orient = int(o.Uint16(e[8:]))
			case dir == 1 && tag == 0x201:
				start = uint64(o.Uint32(e[8:]))
			case dir == 1 && tag == 0x202:
				length = uint64(o.Uint32(e[8:]))
			}
		}
		off = uint64(o.Uint32(t[next:]))
	}
	if length > 0 && start+length <= uint64(len(t)) {
		thumb = t[start : start+length]
	}
	return
}

// rotate applies the EXIF orientation (1 to 8).
func rotate(s *image.RGBA, orient int) image.Image {
	if orient < 2 || orient > 8 {
		return s
	}
	w, h := s.Bounds().Dx(), s.Bounds().Dy()
	dw, dh := w, h
	if orient >= 5 {
		dw, dh = h, w
	}
	d := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var i, j int
			switch orient {
			case 2:
				i, j = w-1-x, y
			case 3:
				i, j = w-1-x, h-1-y
			case 4:
				i, j = x, h-1-y
			case 5:
				i, j = y, x
			case 6:
				i, j = h-1-y, x
			case 7:
				i, j = h-1-y, w-1-x
			case 8:
				i, j = y, w-1-x
			}
			d.SetRGBA(i, j, s.RGBAAt(x, y))
		}
	}
	return d
}

func thumbBytes(p string) (b []byte, err error) {
	defer func() {
		if recover() != nil { // a damaged picture must not take the app down
			err = errors.New("damaged picture")
		}
	}()
	return thumbnail(p)
}
