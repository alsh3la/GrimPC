package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const autostartName = "Grim PC Health"

func autostartOn() bool {
	v, _, _ := readValue(hkcu, runPath, autostartName)
	return v != "" && !turnedOff(hkcu, "Run", autostartName)
}

func setAutostart(on bool) error {
	if !on {
		err := deleteValue(hkcu, runPath, autostartName)
		if errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) {
			return nil
		}
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return errors.Join(writeValue(hkcu, runPath, 0, autostartName, syscall.REG_SZ, wideBytes(`"`+exe+`" --background`)), approve(hkcu, "Run", autostartName, true))
}

func soundSession(f func(Sounds) error) error {
	return withSounds(func(s *winSounds) error { return f(s) })
}

func elevate(j adminJob) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	wait := 2 * time.Minute
	if j.Do == "sandbox" {
		wait = 15 * time.Minute
	}
	code, err := runAsAdmin(exe, "--admin "+jobText(j), wait)
	if err == nil && code != 0 {
		err = errors.New("Windows refused to change that.")
	}
	return err
}

func adminWork(j adminJob) error {
	switch j.Do {
	case "undo":
		if c := j.Change; c.Undo != "" {
			return putBack(c, j.Was)
		}
	case "sandbox":
		cmd := exec.Command(systemExe("Dism.exe"), "/Online", "/Enable-Feature", "/FeatureName:Containers-DisposableClientVM", "/All", "/NoRestart", "/Quiet")
		hide(cmd)
		err := cmd.Run()
		var e *exec.ExitError
		if errors.As(err, &e) && e.ExitCode() == 3010 { // done, after a restart
			return nil
		}
		return err
	}
	return errOdd
}

// pickFile shows the usual Windows window for opening a file.
func pickFile(ctx context.Context) (string, error) {
	raw, err := powershell(ctx, `Add-Type -AssemblyName System.Windows.Forms
$d=New-Object System.Windows.Forms.OpenFileDialog
$d.Title='Choose a program to look at'
$d.Filter='Programs|*.exe;*.msi;*.dll;*.sys;*.bat;*.cmd;*.ps1;*.vbs;*.js;*.zip|All files|*.*'
$d.DereferenceLinks=$true
$f=New-Object System.Windows.Forms.Form
$f.TopMost=$true
if($d.ShowDialog($f) -eq 'OK'){[Console]::Write($d.FileName)}`)
	return strings.TrimSpace(strings.TrimPrefix(string(raw), "\ufeff")), err
}

var tray *Tray

func startTray(a *App, open func()) {
	tray = &Tray{open: open}
	tray.menu = func() []MenuItem {
		on := a.settings().Sound.On
		return []MenuItem{
			{Text: "Open", Do: open},
			{Text: "Take a snapshot now", Do: func() {
				if x, err := a.snapshot("asked"); err == nil {
					a.mu.Lock()
					n := a.counts[x.ID]
					a.mu.Unlock()
					if n == 0 {
						tray.say("Snapshot saved. Nothing changed since the last one.")
					} else {
						tray.say("Snapshot saved. Changes since the last one: " + itoa(n) + ".")
					}
				}
			}},
			{Text: "Sound guard", Checked: on, Do: func() { a.change(func(c *Config) { c.Sound.On = !on }) }},
			{},
			{Text: "Quit", Do: a.quit},
		}
	}
	a.guard.tell = func(text string) {
		if a.settings().Sound.Tell {
			tray.say(text)
		}
	}
	tray.run()
}

func removeTray() {
	if tray != nil {
		tray.remove()
	}
}

/* The window belongs to the browser; here it gets this program's name and icon, also when it is pinned. */

const appID = "RS.GrimPCHealth"

var (
	findWindowEx   = user32.NewProc("FindWindowExW")
	windowText     = user32.NewProc("GetWindowTextW")
	windowThread   = user32.NewProc("GetWindowThreadProcessId")
	windowVisible  = user32.NewProc("IsWindowVisible")
	sendMessage    = user32.NewProc("SendMessageTimeoutW")
	storeInterface = guid(0x886D8EEB, 0x8CF2, 0x4446, 0x8D, 0x02, 0xCD, 0xBA, 0x1D, 0xBD, 0xCF, 0x99)
	appModel       = guid(0x9F4C2855, 0x9F79, 0x4B39, 0xA8, 0xD0, 0xE1, 0xD4, 0x2D, 0xE1, 0xD5, 0xF3)
)

type propertyKey struct {
	set syscall.GUID
	id  uint32
}

// browserProcess finds the browser running this profile: it keeps a hidden window named after the folder.
func browserProcess(profile string) uint32 {
	mine, err := os.Stat(profile)
	if err != nil {
		return 0
	}
	const messageOnly = ^uintptr(2) // HWND_MESSAGE
	for w := uintptr(0); ; {
		w, _, _ = findWindowEx.Call(messageOnly, w, ptr("Chrome_MessageWindow"), 0)
		if w == 0 {
			return 0
		}
		buf := make([]uint16, 1024)
		windowText.Call(w, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if name := syscall.UTF16ToString(buf); name != "" {
			if other, err := os.Stat(name); err == nil && os.SameFile(mine, other) {
				var pid uint32
				windowThread.Call(w, uintptr(unsafe.Pointer(&pid)))
				return pid
			}
		}
	}
}

func windowsOf(pid uint32) (list []uintptr) {
	for w := uintptr(0); ; {
		w, _, _ = findWindowEx.Call(0, w, ptr("Chrome_WidgetWin_1"), 0)
		if w == 0 {
			return
		}
		var owner uint32
		windowThread.Call(w, uintptr(unsafe.Pointer(&owner)))
		if seen, _, _ := windowVisible.Call(w); owner == pid && seen != 0 {
			list = append(list, w)
		}
	}
}

func identify(window uintptr, exe string) {
	var store *unknown
	if hr, _, _ := shell32.NewProc("SHGetPropertyStoreForWindow").Call(window, uintptr(unsafe.Pointer(&storeInterface)), uintptr(unsafe.Pointer(&store))); bad(hr) || store == nil {
		return
	}
	defer store.release()
	// The ID goes last: the taskbar reads the others when it changes.
	for _, p := range []struct {
		id   uint32
		text string
	}{{2, `"` + exe + `"`}, {3, exe + ",0"}, {4, "Grim PC Health"}, {5, appID}} {
		key, value := propertyKey{appModel, p.id}, variant{kind: 31, text: wide(p.text)}
		store.call(6, uintptr(unsafe.Pointer(&key)), uintptr(unsafe.Pointer(&value)))
	}
	store.call(7)
}

func dressWindows(profile, exe string) {
	lockCOM()
	module, _, _ := kernel32.NewProc("GetModuleHandleW").Call(0)
	icon := func(size uintptr) uintptr {
		h, _, _ := user32.NewProc("LoadImageW").Call(module, 1, 1, size, size, 0)
		return h
	}
	send := func(w, msg, a, b uintptr) (out uintptr) {
		sendMessage.Call(w, msg, a, b, 2, 500, uintptr(unsafe.Pointer(&out))) // not when it hangs
		return
	}
	icons := []uintptr{icon(32), icon(256)}
	done := map[uintptr]bool{}
	for ; ; time.Sleep(time.Second) {
		pid := browserProcess(profile)
		if pid == 0 {
			continue
		}
		for _, w := range windowsOf(pid) {
			if !done[w] {
				done[w] = true
				identify(w, exe)
			}
			for kind, h := range icons {
				if h != 0 && send(w, 0x7F, uintptr(kind), 0) != h {
					send(w, 0x80, uintptr(kind), h)
				}
			}
		}
	}
}
