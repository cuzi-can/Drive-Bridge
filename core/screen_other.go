//go:build !windows

package main

import "errors"

// Only Windows PCs can be controlled so far.

const screenSupported = false

type sign struct{}

func showSign(string, func()) *sign { return &sign{} }

func (*sign) close() {}

type grabber struct{}

func (*grabber) grab(Monitor) ([]byte, int, int, error) {
	return nil, 0, 0, errors.New("not available on this device")
}

func (*grabber) free() {}

func monitors() []Monitor { return nil }

func inject(Monitor, InputEvent, *[2]bool) {}

func releaseButtons(*[2]bool) {}
