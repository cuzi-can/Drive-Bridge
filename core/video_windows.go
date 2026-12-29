package main

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// H.264 through Media Foundation, the video encoder that comes with Windows.

var (
	mfplat               = windows.NewLazySystemDLL("mfplat.dll")
	mfStartup            = mfplat.NewProc("MFStartup")
	mfCreateMediaType    = mfplat.NewProc("MFCreateMediaType")
	mfCreateSample       = mfplat.NewProc("MFCreateSample")
	mfCreateMemoryBuffer = mfplat.NewProc("MFCreateMemoryBuffer")
	coCreateInstance     = windows.NewLazySystemDLL("ole32.dll").NewProc("CoCreateInstance")
	clsidH264Encoder     = guid("{6ca50344-051a-4ded-9779-a43305165e35}")
	iidTransform         = guid("{bf94c121-5b05-4e6f-8000-ba598961414d}")
	iidCodecAPI          = guid("{901db4c7-31ce-41a2-85dc-8fa0bf41b8da}")
	mtMajorType          = guid("{48eba18e-f8c9-4687-bf11-0a74c9f96a8f}")
	mtSubtype            = guid("{f7e34c9a-42e8-4714-b74b-cb29d72c35e5}")
	mtAvgBitrate         = guid("{20332624-fb0d-4d9e-bd0d-cbf6786c102e}")
	mtInterlace          = guid("{e2724bb8-e676-4806-b4b2-a8d6efb44ccd}")
	mtFrameSize          = guid("{1652c33d-d6b2-4012-b834-72030849a37d}")
	mtFrameRate          = guid("{c459a2e8-3d2c-4e44-b132-fee5156c7bb0}")
	mtPixelAspect        = guid("{c6376a1e-8d0a-4027-be45-6d9a0ad39bb6}")
	mtProfile            = guid("{ad76a80b-2d5c-4e0b-b375-64e520137036}")
	mtRange              = guid("{c21b8ee5-b956-4071-8daf-325edf5cab11}")
	mtMatrix             = guid("{3e23d450-2c75-4d25-a00e-b91670d12327}")
	mtPrimaries          = guid("{dbfbe4d7-0740-4ee0-8192-850ab0e21935}")
	mtTransfer           = guid("{5fb0fce9-be5c-4935-a811-ec838f8eed93}")
	typeVideo            = guid("{73646976-0000-0010-8000-00aa00389b71}")
	formatH264           = guid("{34363248-0000-0010-8000-00aa00389b71}")
	formatNV12           = guid("{3231564e-0000-0010-8000-00aa00389b71}")
	encRateControl       = guid("{1c0608e9-370c-4710-8a58-cb6181c42423}")
	encLowLatency        = guid("{9c27891a-ed7a-40e1-88e8-b22727a024ee}")
	encMeanBitrate       = guid("{f7222374-2144-4815-b550-a37f8e12ee52}")
	encGOP               = guid("{95f31b26-95a4-41aa-9303-246a7fc6eef1}")
	encBFrames           = guid("{8d390aac-dc5c-4200-b57f-814d04babab2}")
	encSpeed             = guid("{98332df8-03cd-476b-89fa-3f9e442dec9f}")
	encForceKey          = guid("{398c1b98-8353-475a-9ef2-8f265d260345}")
	mfOnce               sync.Once
	mfErr                error
	errNoVideo           = errors.New("this PC has no video encoder")
)

func guid(s string) *windows.GUID {
	g, err := windows.GUIDFromString(s)
	if err != nil {
		panic(err)
	}
	return &g
}

// com is a pointer to a COM object; call runs one of its methods by position.
type com uintptr

func (o com) call(n int, args ...uintptr) error {
	table := *(*unsafe.Pointer)(*(*unsafe.Pointer)(unsafe.Pointer(&o)))
	fn := *(*uintptr)(unsafe.Add(table, n*int(unsafe.Sizeof(uintptr(0)))))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{uintptr(o)}, args...)...)
	if int32(r) < 0 {
		return hresult(r)
	}
	return nil
}

type hresult uint32

func (h hresult) Error() string { return fmt.Sprintf("video encoder error %08x", uint32(h)) }

func (o *com) release() {
	if *o != 0 {
		o.call(2)
		*o = 0
	}
}

// ptr passes the address of a Go variable to COM. Go moves variables that live on
// a stack, so this makes sure that p lives on the heap, where it stays put. The
// caller must still use the variable afterwards, or it could be freed too early.
func ptr[T any](p *T) uintptr {
	if keepOnHeap {
		heapSink = unsafe.Pointer(p)
	}
	return uintptr(unsafe.Pointer(p))
}

var (
	keepOnHeap = len(os.Args) < 0 // never true, but the compiler cannot know
	heapSink   unsafe.Pointer
)

func (o com) setU32(k *windows.GUID, v uint32) { o.call(21, ptr(k), uintptr(v)) }
func (o com) setPair(k *windows.GUID, a, b int) {
	o.call(22, ptr(k), uintptr(uint64(a)<<32|uint64(uint32(b))))
}
func (o com) setGUID(k, v *windows.GUID) { o.call(24, ptr(k), ptr(v)) }

type variant struct {
	kind uint16
	_    [6]byte
	val  uint64
	_    uint64
}

func (o com) tune(k *windows.GUID, kind uint16, v uint64) error {
	x := variant{kind: kind, val: v}
	err := o.call(9, ptr(k), ptr(&x))
	runtime.KeepAlive(&x)
	return err
}

const vtBool, vtU32 = 11, 19

type encoder struct {
	mft, api com
	w, h     int
	n        int64
	outSize  uint32
	ownsOut  bool // the encoder brings its own output samples
}

const videoRate = 60

func hasVideo() bool {
	return mfplat.Load() == nil
}

// comThread prepares the calling goroutine for using the encoder.
func comThread() func() {
	runtime.LockOSThread()
	windows.CoInitializeEx(0, windows.COINIT_MULTITHREADED)
	return func() {
		windows.CoUninitialize()
		runtime.UnlockOSThread()
	}
}

func newEncoder(w, h, bitrate int) (*encoder, error) {
	mfOnce.Do(func() {
		if err := mfStartup.Find(); err != nil {
			mfErr = errNoVideo
			return
		}
		if r, _, _ := mfStartup.Call(0x00020070, 0); int32(r) < 0 {
			mfErr = errNoVideo
		}
	})
	if mfErr != nil {
		return nil, mfErr
	}
	e := &encoder{w: w, h: h}
	if r, _, _ := coCreateInstance.Call(ptr(clsidH264Encoder), 0, 1, ptr(iidTransform), ptr(&e.mft)); int32(r) < 0 {
		return nil, errNoVideo
	}
	if err := e.mft.call(0, ptr(iidCodecAPI), ptr(&e.api)); err != nil {
		e.close()
		return nil, err
	}
	e.api.tune(encRateControl, vtU32, 0) // steady size, so that no picture is held up
	e.api.tune(encLowLatency, vtBool, 0xFFFF)
	e.api.tune(encMeanBitrate, vtU32, uint64(bitrate))
	e.api.tune(encGOP, vtU32, 3600)
	e.api.tune(encBFrames, vtU32, 0)
	e.api.tune(encSpeed, vtU32, 0)
	for _, output := range []bool{true, false} {
		var t com
		if r, _, _ := mfCreateMediaType.Call(ptr(&t)); int32(r) < 0 {
			e.close()
			return nil, hresult(r)
		}
		t.setGUID(mtMajorType, typeVideo)
		t.setPair(mtFrameSize, w, h)
		t.setPair(mtFrameRate, videoRate, 1)
		t.setPair(mtPixelAspect, 1, 1)
		t.setU32(mtInterlace, 2)
		t.setU32(mtRange, 2)
		t.setU32(mtMatrix, 1)
		t.setU32(mtPrimaries, 2)
		t.setU32(mtTransfer, 5)
		method := 15
		if output {
			method = 16
			t.setGUID(mtSubtype, formatH264)
			t.setU32(mtAvgBitrate, uint32(bitrate))
			t.setU32(mtProfile, 77)
		} else {
			t.setGUID(mtSubtype, formatNV12)
		}
		err := e.mft.call(method, 0, uintptr(t), 0)
		t.release()
		if err != nil {
			e.close()
			return nil, err
		}
	}
	var info struct{ flags, size, align uint32 }
	if err := e.mft.call(7, 0, ptr(&info)); err != nil {
		e.close()
		return nil, err
	}
	e.ownsOut = info.flags&0x300 != 0
	e.outSize = max(info.size, uint32(w*h))
	e.mft.call(23, 0x10000000, 0)
	e.mft.call(23, 0x10000003, 0)
	return e, nil
}

func (e *encoder) close() {
	e.api.release()
	e.mft.release()
}

func (e *encoder) setBitrate(b int) { e.api.tune(encMeanBitrate, vtU32, uint64(b)) }

func newSample(size uint32) (sample, buf com, err error) {
	if r, _, _ := mfCreateSample.Call(ptr(&sample)); int32(r) < 0 {
		return 0, 0, hresult(r)
	}
	if r, _, _ := mfCreateMemoryBuffer.Call(uintptr(size), ptr(&buf)); int32(r) < 0 {
		sample.release()
		return 0, 0, hresult(r)
	}
	sample.call(42, uintptr(buf))
	return sample, buf, nil
}

// encode compresses one picture given as BGRA pixels. The result can be empty
// if the encoder wants more pictures first.
func (e *encoder) encode(pix []byte, key bool) ([]byte, error) {
	if key {
		e.api.tune(encForceKey, vtU32, 1)
	}
	size := uint32(e.w * e.h * 3 / 2)
	in, buf, err := newSample(size)
	if err != nil {
		return nil, err
	}
	defer in.release()
	defer buf.release()
	var p unsafe.Pointer
	if err := buf.call(3, ptr(&p), 0, 0); err != nil {
		return nil, err
	}
	toNV12(unsafe.Slice((*byte)(p), size), pix, e.w, e.h)
	buf.call(4)
	buf.call(6, uintptr(size))
	const tick = 10_000_000 / videoRate
	in.call(36, uintptr(e.n*tick))
	in.call(38, tick)
	e.n++
	if err := e.mft.call(24, 0, uintptr(in), 0); err != nil {
		return nil, err
	}
	var out []byte
	for {
		b, more, err := e.output()
		if err != nil {
			return nil, err
		}
		if !more {
			return out, nil
		}
		out = append(out, b...)
	}
}

func (e *encoder) output() ([]byte, bool, error) {
	var d struct {
		id     uint32
		sample com
		status uint32
		events com
	}
	if !e.ownsOut {
		s, b, err := newSample(e.outSize)
		if err != nil {
			return nil, false, err
		}
		b.release()
		d.sample = s
	}
	var status uint32
	err := e.mft.call(25, 0, 1, ptr(&d), ptr(&status))
	runtime.KeepAlive(&status)
	d.events.release()
	defer d.sample.release()
	if err == hresult(0xC00D6D72) { // needs more input
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var buf com
	if err := d.sample.call(41, ptr(&buf)); err != nil {
		return nil, false, err
	}
	defer buf.release()
	var p unsafe.Pointer
	var n uint32
	if err := buf.call(3, ptr(&p), 0, ptr(&n)); err != nil {
		return nil, false, err
	}
	b := append([]byte(nil), unsafe.Slice((*byte)(p), n)...)
	buf.call(4)
	return b, true, nil
}

// toNV12 converts BGRA to the layout video uses: full brightness, and colour
// for every second pixel (BT.709, video range). w and h must be even.
func toNV12(dst, src []byte, w, h int) {
	workers := max(1, min(8, runtime.GOMAXPROCS(0)/2))
	rows := (h/2 + workers - 1) / workers * 2
	var wg sync.WaitGroup
	for from := 0; from < h; from += rows {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for y := from; y < min(from+rows, h); y += 2 {
				a, b := src[y*w*4:][:w*4], src[(y+1)*w*4:][:w*4]
				ya, yb := dst[y*w:][:w], dst[(y+1)*w:][:w]
				uv := dst[w*h+y/2*w:][:w]
				for x := 0; x+1 < w; x += 2 {
					i := x * 4
					p, q := a[i:i+8:i+8], b[i:i+8:i+8]
					b0, g0, r0 := int32(p[0]), int32(p[1]), int32(p[2])
					b1, g1, r1 := int32(p[4]), int32(p[5]), int32(p[6])
					b2, g2, r2 := int32(q[0]), int32(q[1]), int32(q[2])
					b3, g3, r3 := int32(q[4]), int32(q[5]), int32(q[6])
					ya[x] = byte((47*r0 + 157*g0 + 16*b0 + 4224) >> 8)
					ya[x+1] = byte((47*r1 + 157*g1 + 16*b1 + 4224) >> 8)
					yb[x] = byte((47*r2 + 157*g2 + 16*b2 + 4224) >> 8)
					yb[x+1] = byte((47*r3 + 157*g3 + 16*b3 + 4224) >> 8)
					r, g, bl := r0+r1+r2+r3, g0+g1+g2+g3, b0+b1+b2+b3
					uv[x] = byte((-26*r - 86*g + 112*bl + 131584) >> 10)
					uv[x+1] = byte((112*r - 102*g - 10*bl + 131584) >> 10)
				}
			}
		}()
	}
	wg.Wait()
}
