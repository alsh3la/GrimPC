package main

import (
	"errors"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

/* Core Audio. Choosing devices for the whole PC and for one app has no official way in; these are the same calls the
   Windows sound settings make, which other sound tools use as well. */

var (
	combase     = syscall.NewLazyDLL("combase.dll")
	enumClass   = guid(0xBCDE0395, 0xE52F, 0x467C, 0x8E, 0x3D, 0xC4, 0x57, 0x92, 0x91, 0x69, 0x2E)
	enumIface   = guid(0xA95664D2, 0x9614, 0x4F35, 0xA7, 0x46, 0xDE, 0x8D, 0xB6, 0x36, 0x17, 0xE6)
	policyClass = guid(0x870AF99C, 0x171D, 0x4F9E, 0xAF, 0x0D, 0xE6, 0x3D, 0xF4, 0x0C, 0x2B, 0xC9)
	policyIface = guid(0xF8679F50, 0x850A, 0x41CF, 0x9C, 0x72, 0x43, 0x0F, 0x29, 0x02, 0x90, 0xC8)
	sessionsID  = guid(0x77AA99A0, 0x1BD6, 0x484F, 0x8B, 0xC7, 0x2C, 0x65, 0x4C, 0x9A, 0x9B, 0x6F)
	sessionID   = guid(0xBFB7FF88, 0x7239, 0x4FC9, 0x8F, 0xA2, 0x07, 0xC9, 0x50, 0xBE, 0x9C, 0x6D)
	// The app part changed its number in Windows 10 21H2; both have the methods in the same places.
	appPolicies = []syscall.GUID{
		guid(0xAB3D4648, 0xE242, 0x459F, 0xB0, 0x2F, 0x54, 0x1C, 0x70, 0x30, 0x63, 0x24),
		guid(0x2A59116D, 0x6C4F, 0x45E0, 0xA7, 0x4F, 0x70, 0x7E, 0x3F, 0xEF, 0x92, 0x58),
	}
	friendlyName = struct {
		set syscall.GUID
		id  uint32
	}{guid(0xA45C254E, 0xDF1C, 0x4EFD, 0x80, 0x20, 0x67, 0xD1, 0x46, 0xA8, 0x50, 0xE0), 14}
)

type winSounds struct {
	list   *unknown
	policy *unknown
	apps   *unknown
}

// openSounds must be used and closed on one locked thread.
func openSounds() (*winSounds, error) {
	ole32.NewProc("CoInitializeEx").Call(0, 0)
	list, err := createCOM(enumClass, enumIface)
	if err != nil {
		return nil, err
	}
	s := &winSounds{list: list}
	s.policy, _ = createCOM(policyClass, policyIface)
	if combase.NewProc("RoGetActivationFactory").Find() == nil {
		class := hstring("Windows.Media.Internal.AudioPolicyConfig")
		defer freeString(class)
		for i := range appPolicies {
			var out *unknown
			if hr, _, _ := combase.NewProc("RoGetActivationFactory").Call(class, uintptr(unsafe.Pointer(&appPolicies[i])), uintptr(unsafe.Pointer(&out))); !bad(hr) && out != nil {
				s.apps = out
				break
			}
		}
	}
	return s, nil
}

func (s *winSounds) close() {
	s.apps.release()
	s.policy.release()
	s.list.release()
}

// withSounds runs f on its own thread, which COM wants.
func withSounds(f func(*winSounds) error) error {
	done := make(chan error)
	go func() {
		runtime.LockOSThread() // ends with the goroutine, COM and all
		s, err := openSounds()
		if err == nil {
			err = f(s)
			s.close()
		}
		done <- err
	}()
	return <-done
}

func hstring(s string) (h uintptr) {
	u, _ := syscall.UTF16FromString(s)
	combase.NewProc("WindowsCreateString").Call(uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), uintptr(unsafe.Pointer(&h)))
	return
}
func freeString(h uintptr) { combase.NewProc("WindowsDeleteString").Call(h) }
func readString(h uintptr) string {
	var n uint32
	p, _, _ := combase.NewProc("WindowsGetStringRawBuffer").Call(h, uintptr(unsafe.Pointer(&n)))
	if p == 0 || n == 0 {
		return ""
	}
	return syscall.UTF16ToString(unsafe.Slice(*(**uint16)(unsafe.Pointer(&p)), n))
}

func deviceID(d *unknown) string {
	var p *uint16
	if bad(d.call(5, uintptr(unsafe.Pointer(&p)))) || p == nil {
		return ""
	}
	defer freeCOM(p)
	return fromWide(p)
}

type variant struct {
	kind uint16
	_    [6]byte
	text *uint16
	_    uintptr
}

func deviceName(d *unknown) string {
	var store *unknown
	if bad(d.call(4, 0, uintptr(unsafe.Pointer(&store)))) || store == nil {
		return ""
	}
	defer store.release()
	var v variant
	if bad(store.call(5, uintptr(unsafe.Pointer(&friendlyName)), uintptr(unsafe.Pointer(&v)))) || v.kind != 31 {
		return ""
	}
	name := fromWide(v.text)
	ole32.NewProc("PropVariantClear").Call(uintptr(unsafe.Pointer(&v)))
	return name
}

func (s *winSounds) each(flow int, mask uintptr, f func(*unknown)) error {
	var all *unknown
	if hr := s.list.call(3, uintptr(flow), mask, uintptr(unsafe.Pointer(&all))); bad(hr) || all == nil {
		return syscall.Errno(uint32(hr))
	}
	defer all.release()
	var n uint32
	all.call(3, uintptr(unsafe.Pointer(&n)))
	for i := uint32(0); i < n; i++ {
		var d *unknown
		if !bad(all.call(4, uintptr(i), uintptr(unsafe.Pointer(&d)))) && d != nil {
			f(d)
			d.release()
		}
	}
	return nil
}

func (s *winSounds) Devices() (out []Device, err error) {
	for _, flow := range []int{playback, recorder} {
		if err = s.each(flow, 0xB, func(d *unknown) { // working, turned off, unplugged
			var state uint32
			d.call(6, uintptr(unsafe.Pointer(&state)))
			out = append(out, Device{deviceID(d), deviceName(d), flow, state == 1})
		}); err != nil {
			return
		}
	}
	return
}

func role(calls bool) uintptr {
	if calls {
		return 2
	}
	return 0
}

var errNoDevice = errors.New("There is no sound device.")

func (s *winSounds) Default(flow int, calls bool) (string, error) {
	var d *unknown
	if bad(s.list.call(4, uintptr(flow), role(calls), uintptr(unsafe.Pointer(&d)))) || d == nil {
		return "", errNoDevice
	}
	defer d.release()
	return deviceID(d), nil
}

func (s *winSounds) SetDefault(id string, calls bool) error {
	if s.policy == nil {
		return errors.New("This Windows doesn't let programs choose the sound device.")
	}
	roles := []uintptr{0, 1}
	if calls {
		roles = []uintptr{2}
	}
	for _, r := range roles {
		if hr := s.policy.call(13, ptr(id), r); bad(hr) {
			return syscall.Errno(uint32(hr))
		}
	}
	return nil
}

// Apps are the running programs, with the ones that have sound open first in line.
func (s *winSounds) Apps() (out []Running) {
	playing := map[uint32]bool{}
	for _, flow := range []int{playback, recorder} {
		s.each(flow, 1, func(d *unknown) {
			var manager, list *unknown
			if bad(d.call(3, uintptr(unsafe.Pointer(&sessionsID)), 23, 0, uintptr(unsafe.Pointer(&manager)))) || manager == nil {
				return
			}
			defer manager.release()
			if bad(manager.call(5, uintptr(unsafe.Pointer(&list)))) || list == nil {
				return
			}
			defer list.release()
			var n int32
			list.call(3, uintptr(unsafe.Pointer(&n)))
			for i := int32(0); i < n; i++ {
				var one, more *unknown
				if bad(list.call(4, uintptr(i), uintptr(unsafe.Pointer(&one)))) || one == nil {
					continue
				}
				if !bad(one.call(0, uintptr(unsafe.Pointer(&sessionID)), uintptr(unsafe.Pointer(&more)))) && more != nil {
					var pid uint32
					more.call(14, uintptr(unsafe.Pointer(&pid)))
					playing[pid] = true
					more.release()
				}
				one.release()
			}
		})
	}
	for _, p := range processes() {
		if p.pid > 4 {
			out = append(out, Running{p.name, p.pid, playing[p.pid]})
		}
	}
	return
}

// The app part writes a device's ID as a device path.
var pathEnds = [2]string{"#{e6327cad-dcec-4949-ae8a-991e976a79d2}", "#{2eef81be-33fa-4800-9670-1cd474972c3f}"}

const pathStart = `\\?\SWD#MMDEVAPI#`

var errNoApps = errors.New("This Windows doesn't let programs choose a device per app.")

func (s *winSounds) AppDevice(pid uint32, flow int) (string, error) {
	if s.apps == nil {
		return "", errNoApps
	}
	var h uintptr
	if hr := s.apps.call(26, uintptr(pid), uintptr(flow), 1, uintptr(unsafe.Pointer(&h))); bad(hr) {
		return "", syscall.Errno(uint32(hr))
	}
	defer freeString(h)
	id := strings.TrimPrefix(readString(h), pathStart)
	if i := strings.LastIndex(id, "#"); i > 0 {
		id = id[:i]
	}
	return id, nil
}

// SetAppDevice also works before the app makes a sound; an empty ID gives it the default again.
func (s *winSounds) SetAppDevice(pid uint32, flow int, id string) error {
	if s.apps == nil {
		return errNoApps
	}
	var h uintptr
	if id != "" {
		h = hstring(pathStart + id + pathEnds[flow])
		defer freeString(h)
	}
	for _, r := range []uintptr{0, 1} {
		if hr := s.apps.call(25, uintptr(pid), uintptr(flow), r, h); bad(hr) {
			return syscall.Errno(uint32(hr))
		}
	}
	return nil
}

var defaults = []struct {
	key, name string
	flow      int
	calls     bool
}{{"default|output", "Main output", playback, false}, {"default|calls", "Output for calls", playback, true},
	{"default|input", "Main microphone", recorder, false}, {"default|inputcalls", "Microphone for calls", recorder, true}}

func soundFacts() (facts, error) {
	out := facts{}
	err := withSounds(func(s *winSounds) error {
		list, err := s.Devices()
		if err != nil {
			return err
		}
		for _, d := range defaults {
			if id, err := s.Default(d.flow, d.calls); err == nil {
				out[d.key] = Item{Name: d.name, Value: nameOf(list, id), Raw: id}
			}
		}
		for _, d := range list {
			state := "Ready"
			if !d.Ready {
				state = "Off or unplugged"
			}
			out["device|"+d.ID] = Item{Name: d.Name, Value: state, Detail: []string{"Output", "Microphone"}[d.Flow]}
		}
		return nil
	})
	return out, err
}

func undoSound(c Change, was *Item) error {
	for _, d := range defaults {
		if d.key == c.Key && was != nil {
			return withSounds(func(s *winSounds) error {
				list, err := s.Devices()
				if err != nil {
					return err
				}
				want := find(list, d.flow, Wanted{was.Raw, was.Value})
				if want == nil {
					return errors.New("That device isn't connected now.")
				}
				return s.SetDefault(want.ID, d.calls)
			})
		}
	}
	return errOdd
}
