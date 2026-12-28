package main

import (
	"errors"
	"unsafe"
)

func withScreen(name string, f func(dc uintptr) bool) error {
	dc, _, _ := gdi32.NewProc("CreateDCW").Call(ptr("DISPLAY"), ptr(name), 0, 0)
	if dc == 0 {
		return errors.New("That screen isn't connected.")
	}
	defer gdi32.NewProc("DeleteDC").Call(dc)
	if !f(dc) {
		return errors.New("Windows didn't accept the correction. Turn HDR off for this screen, and try a lower strength.")
	}
	return nil
}

func setRamp(name string, r Ramp) error {
	return withScreen(name, func(dc uintptr) bool {
		ok, _, _ := gdi32.NewProc("SetDeviceGammaRamp").Call(dc, uintptr(unsafe.Pointer(&r)))
		return ok != 0
	})
}

func getRamp(name string) (r Ramp, err error) {
	err = withScreen(name, func(dc uintptr) bool {
		ok, _, _ := gdi32.NewProc("GetDeviceGammaRamp").Call(dc, uintptr(unsafe.Pointer(&r)))
		return ok != 0
	})
	return
}

type Screen struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func screenList() []Screen {
	out := []Screen{}
	for _, id := range screens() {
		out = append(out, Screen{id, first(monitorName(id), "Screen")})
	}
	return out
}
