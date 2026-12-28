package main

import (
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

/* The small icon by the clock: the window can be closed while the guard goes on. */

type notifyIcon struct {
	size             uint32
	window           uintptr
	id, flags, msg   uint32
	icon             uintptr
	tip              [128]uint16
	state, stateMask uint32
	info             [256]uint16
	version          uint32
	infoTitle        [64]uint16
	infoFlags        uint32
	guid             syscall.GUID
	balloon          uintptr
}

type point struct{ x, y int32 }
type winMsg struct {
	window  uintptr
	message uint32
	w, l    uintptr
	time    uint32
	at      point
}
type windowClass struct {
	size, style            uint32
	proc                   uintptr
	clsExtra, wndExtra     int32
	instance, icon, cursor uintptr
	background             uintptr
	menu, name             *uint16
	small                  uintptr
}

type Tray struct {
	mu   sync.Mutex
	data notifyIcon
	menu func() []MenuItem
	open func()
}

type MenuItem struct {
	Text    string
	Checked bool
	Do      func()
}

var notify = shell32.NewProc("Shell_NotifyIconW")

func put(dst []uint16, s string) {
	u, _ := syscall.UTF16FromString(s)
	if len(u) > len(dst) {
		u = append(u[:len(dst)-1], 0)
	}
	clear(dst)
	copy(dst, u)
}

const trayMessage = 0x8001

func (t *Tray) run() {
	runtime.LockOSThread()
	module, _, _ := kernel32.NewProc("GetModuleHandleW").Call(0)
	icon, _, _ := user32.NewProc("LoadImageW").Call(module, 1, 1, 0, 0, 0x40)
	restarted, _, _ := user32.NewProc("RegisterWindowMessageW").Call(ptr("TaskbarCreated"))
	defProc := user32.NewProc("DefWindowProcW")
	class := windowClass{name: wide("GrimPCTray"), instance: module}
	class.size = uint32(unsafe.Sizeof(class))
	class.proc = syscall.NewCallback(func(w uintptr, m uint32, a, b uintptr) uintptr {
		switch {
		case m == trayMessage && (b&0xFFFF == 0x202 || b&0xFFFF == 0x405): // a click, or on the notification
			go t.open()
			return 0
		case m == trayMessage && b&0xFFFF == 0x205:
			t.popup(w)
			return 0
		case uintptr(m) == restarted: // Explorer started again
			t.mu.Lock()
			notify.Call(0, uintptr(unsafe.Pointer(&t.data)))
			t.mu.Unlock()
			return 0
		}
		r, _, _ := defProc.Call(w, uintptr(m), a, b)
		return r
	})
	user32.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&class)))
	window, _, _ := user32.NewProc("CreateWindowExW").Call(0, ptr("GrimPCTray"), ptr("Grim PC Health"), 0, 0, 0, 0, 0, 0, 0, module, 0)
	if window == 0 {
		return
	}
	t.mu.Lock()
	t.data = notifyIcon{window: window, id: 1, flags: 7, msg: trayMessage, icon: icon}
	t.data.size = uint32(unsafe.Sizeof(t.data))
	put(t.data.tip[:], "Grim PC Health")
	notify.Call(0, uintptr(unsafe.Pointer(&t.data)))
	t.mu.Unlock()
	var m winMsg
	for {
		if r, _, _ := user32.NewProc("GetMessageW").Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0); int32(r) <= 0 {
			return
		}
		user32.NewProc("TranslateMessage").Call(uintptr(unsafe.Pointer(&m)))
		user32.NewProc("DispatchMessageW").Call(uintptr(unsafe.Pointer(&m)))
	}
}

func (t *Tray) popup(window uintptr) {
	menu, _, _ := user32.NewProc("CreatePopupMenu").Call()
	items := t.menu()
	for i, item := range items {
		flags := uintptr(0)
		if item.Checked {
			flags = 8
		}
		if item.Text == "" {
			flags = 0x800
		}
		user32.NewProc("AppendMenuW").Call(menu, flags, uintptr(i+1), ptr(item.Text))
	}
	var p point
	user32.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&p)))
	user32.NewProc("SetForegroundWindow").Call(window)
	r, _, _ := user32.NewProc("TrackPopupMenu").Call(menu, 0x100, uintptr(p.x), uintptr(p.y), 0, window, 0)
	user32.NewProc("DestroyMenu").Call(menu)
	if i := int(r) - 1; i >= 0 && i < len(items) && items[i].Do != nil {
		go items[i].Do()
	}
}

func (t *Tray) say(text string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.data.window == 0 {
		return
	}
	d := t.data
	d.flags |= 0x10
	put(d.info[:], text)
	put(d.infoTitle[:], "Grim PC Health")
	d.infoFlags = 0x10 // without a sound
	notify.Call(1, uintptr(unsafe.Pointer(&d)))
}

func (t *Tray) remove() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.data.window != 0 {
		notify.Call(2, uintptr(unsafe.Pointer(&t.data)))
	}
}
