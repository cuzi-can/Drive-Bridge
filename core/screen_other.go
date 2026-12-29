//go:build android

package main

import "errors"

// Phones control PCs, not the other way round.

func screenSupported() bool { return false }

type sign struct{}

func showSign(string, func()) *sign { return &sign{} }

func (*sign) close() {}

type grabber struct{ limit int }

func (*grabber) grab(Monitor) ([]byte, int, int, error) {
	return nil, 0, 0, errors.New("not available on this device")
}

func (*grabber) free() {}

func monitors() []Monitor { return nil }

func inject(Monitor, InputEvent, *heldInput) {}

func (*heldInput) release() {}

func (*heldInput) repeat() {}

const videoRate = 60

type encoder struct{}

func hasVideo() bool { return false }

func newEncoder(int, int, int) (*encoder, error) { return nil, errNoVideo }

func (*encoder) encode([]byte, bool) ([]byte, error) { return nil, errNoVideo }

func (*encoder) setBitrate(int) {}

func (*encoder) close() {}

func comThread() func() { return func() {} }

var errNoVideo = errors.New("this device has no video encoder")
