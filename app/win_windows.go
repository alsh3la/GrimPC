package main

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	ole32    = syscall.NewLazyDLL("ole32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	advapi32 = syscall.NewLazyDLL("advapi32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	powrprof = syscall.NewLazyDLL("powrprof.dll")
)

func wide(s string) *uint16 {
	p, err := syscall.UTF16PtrFromString(s)
	if err != nil {
		p, _ = syscall.UTF16PtrFromString("")
	}
	return p
}

func ptr(s string) uintptr { return uintptr(unsafe.Pointer(wide(s))) }

func fromWide(p *uint16) string {
	if p == nil {
		return ""
	}
	n := 0
	for q := unsafe.Pointer(p); *(*uint16)(q) != 0; q = unsafe.Add(q, 2) {
		n++
	}
	return string(utf16.Decode(unsafe.Slice(p, n)))
}

func dataFolder() string { return filepath.Join(os.Getenv("LOCALAPPDATA"), "GrimPC") }

func message(text string) {
	user32.NewProc("MessageBoxW").Call(0, ptr(text), ptr("Grim PC Health"), 0x30)
}

func hide(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}

func systemExe(name string) string { return filepath.Join(os.Getenv("SystemRoot"), "System32", name) }

// powershell runs a script of ours; values go in as environment variables, never as code.
func powershell(ctx context.Context, script string, env ...string) ([]byte, error) {
	script = "$ProgressPreference='SilentlyContinue';$ErrorActionPreference='SilentlyContinue';[Console]::OutputEncoding=[Text.Encoding]::UTF8\n" + script
	codes := utf16.Encode([]rune(script))
	raw := make([]byte, 0, len(codes)*2)
	for _, c := range codes {
		raw = append(raw, byte(c), byte(c>>8))
	}
	cmd := exec.CommandContext(ctx, systemExe(`WindowsPowerShell\v1.0\powershell.exe`), "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-EncodedCommand", base64.StdEncoding.EncodeToString(raw))
	// Started from PowerShell 7, its module path would come along and Windows' own modules wouldn't load.
	for _, e := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(e), "PSMODULEPATH=") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	cmd.Env = append(cmd.Env, env...)
	hide(cmd)
	return cmd.Output()
}

/* Registry. */

const (
	hkcu = syscall.HKEY_CURRENT_USER
	hklm = syscall.HKEY_LOCAL_MACHINE
	wow  = 0x0200 // KEY_WOW64_32KEY
)

var (
	regSet    = advapi32.NewProc("RegSetValueExW")
	regCreate = advapi32.NewProc("RegCreateKeyExW")
	regDelete = advapi32.NewProc("RegDeleteValueW")
	regValue  = advapi32.NewProc("RegEnumValueW")
	regMUI    = advapi32.NewProc("RegLoadMUIStringW")
)

type Key struct{ h syscall.Handle }

func openKey(root syscall.Handle, path string, view uint32) (Key, error) {
	var h syscall.Handle
	err := syscall.RegOpenKeyEx(root, wide(path), 0, syscall.KEY_READ|view, &h)
	return Key{h}, err
}

func (k Key) close() { syscall.RegCloseKey(k.h) }

func (k Key) raw(name string) ([]byte, uint32) {
	var kind, size uint32
	if syscall.RegQueryValueEx(k.h, wide(name), nil, &kind, nil, &size) != nil || size == 0 || size > 1<<20 {
		return nil, 0
	}
	buf := make([]byte, size+2)
	if syscall.RegQueryValueEx(k.h, wide(name), nil, &kind, &buf[0], &size) != nil {
		return nil, 0
	}
	return buf[:size], kind
}

func text(raw []byte) string {
	u := make([]uint16, len(raw)/2)
	for i := range u {
		u[i] = uint16(raw[2*i]) | uint16(raw[2*i+1])<<8
	}
	return syscall.UTF16ToString(u)
}

func (k Key) str(name string) string {
	raw, kind := k.raw(name)
	if kind != syscall.REG_SZ && kind != syscall.REG_EXPAND_SZ {
		return ""
	}
	return text(raw)
}

func (k Key) num(name string) (uint32, bool) {
	raw, kind := k.raw(name)
	if kind != syscall.REG_DWORD || len(raw) < 4 {
		return 0, false
	}
	return uint32(raw[0]) | uint32(raw[1])<<8 | uint32(raw[2])<<16 | uint32(raw[3])<<24, true
}

// label reads a name that may be a reference into a DLL, such as "@%SystemRoot%\\x.dll,-1".
func (k Key) label(name string) string {
	s := k.str(name)
	if !strings.HasPrefix(s, "@") {
		return s
	}
	buf := make([]uint16, 512)
	if r, _, _ := regMUI.Call(uintptr(k.h), ptr(name), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)*2), 0, 0, 0); r == 0 {
		return syscall.UTF16ToString(buf)
	}
	return ""
}

func (k Key) keys() (out []string) {
	buf := make([]uint16, 256)
	for i := uint32(0); ; i++ {
		n := uint32(len(buf))
		if syscall.RegEnumKeyEx(k.h, i, &buf[0], &n, nil, nil, nil, nil) != nil {
			return
		}
		out = append(out, syscall.UTF16ToString(buf[:n]))
	}
}

func (k Key) values() (out []string) {
	buf := make([]uint16, 16384)
	for i := uintptr(0); ; i++ {
		n := uint32(len(buf))
		if r, _, _ := regValue.Call(uintptr(k.h), i, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)), 0, 0, 0, 0); r != 0 {
			return
		}
		out = append(out, syscall.UTF16ToString(buf[:n]))
	}
}

func writeValue(root syscall.Handle, path string, view uint32, name string, kind uint32, data []byte) error {
	var h syscall.Handle
	if r, _, _ := regCreate.Call(uintptr(root), ptr(path), 0, 0, 0, uintptr(syscall.KEY_SET_VALUE|view), 0, uintptr(unsafe.Pointer(&h)), 0); r != 0 {
		return syscall.Errno(r)
	}
	defer syscall.RegCloseKey(h)
	if len(data) == 0 {
		return errors.New("nothing to write")
	}
	if r, _, _ := regSet.Call(uintptr(h), ptr(name), 0, uintptr(kind), uintptr(unsafe.Pointer(&data[0])), uintptr(len(data))); r != 0 {
		return syscall.Errno(r)
	}
	return nil
}

func deleteValue(root syscall.Handle, path string, name string) error {
	var h syscall.Handle
	if err := syscall.RegOpenKeyEx(root, wide(path), 0, syscall.KEY_SET_VALUE, &h); err != nil {
		return err
	}
	defer syscall.RegCloseKey(h)
	if r, _, _ := regDelete.Call(uintptr(h), ptr(name)); r != 0 {
		return syscall.Errno(r)
	}
	return nil
}

func wideBytes(s string) []byte {
	u, _ := syscall.UTF16FromString(s)
	out := make([]byte, 0, len(u)*2)
	for _, c := range u {
		out = append(out, byte(c), byte(c>>8))
	}
	return out
}

/* Running this program again as administrator, which Windows asks the person about. */

type execInfo struct {
	size     uint32
	mask     uint32
	window   uintptr
	verb     *uint16
	file     *uint16
	params   *uint16
	dir      *uint16
	show     int32
	inst     uintptr
	idList   uintptr
	class    *uint16
	classKey uintptr
	hotKey   uint32
	icon     uintptr
	process  syscall.Handle
}

var errDeclined = errors.New("Windows asked for permission and it wasn't given.")

func runAsAdmin(exe, params string, wait time.Duration) (uint32, error) {
	info := execInfo{mask: 0x40 | 0x400, verb: wide("runas"), file: wide(exe), params: wide(params), show: 0}
	info.size = uint32(unsafe.Sizeof(info))
	if r, _, err := shell32.NewProc("ShellExecuteExW").Call(uintptr(unsafe.Pointer(&info))); r == 0 {
		if errors.Is(err, syscall.Errno(1223)) {
			return 1, errDeclined
		}
		return 1, err
	}
	defer syscall.CloseHandle(info.process)
	if e, _ := syscall.WaitForSingleObject(info.process, uint32(wait/time.Millisecond)); e != 0 {
		return 1, errors.New("It is taking too long.")
	}
	var code uint32
	err := syscall.GetExitCodeProcess(info.process, &code)
	return code, err
}

func isAdmin() bool {
	r, _, _ := shell32.NewProc("IsUserAnAdmin").Call()
	return r != 0
}

/* Processes. */

type process struct {
	pid, parent uint32
	name        string // as it is on disk
}

func processes() (out []process) {
	h, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return
	}
	defer syscall.CloseHandle(h)
	var e syscall.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = syscall.Process32First(h, &e); err == nil; err = syscall.Process32Next(h, &e) {
		out = append(out, process{e.ProcessID, e.ParentProcessID, syscall.UTF16ToString(e.ExeFile[:])})
	}
	return
}

func processPath(pid uint32) string {
	h, err := syscall.OpenProcess(0x1000, false, pid) // PROCESS_QUERY_LIMITED_INFORMATION
	if err != nil {
		return ""
	}
	defer syscall.CloseHandle(h)
	buf := make([]uint16, 1024)
	n := uint32(len(buf))
	kernel32.NewProc("QueryFullProcessImageNameW").Call(uintptr(h), 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)))
	return syscall.UTF16ToString(buf[:n])
}

func shellOpen(target, args string) error {
	if r, _, err := shell32.NewProc("ShellExecuteW").Call(0, ptr("open"), ptr(target), ptr(args), 0, 1); r <= 32 {
		return err
	}
	return nil
}

/* COM without a library: methods are called by their place in the table. */

type unknown struct{ methods *[64]uintptr }

func (u *unknown) call(method int, args ...uintptr) uintptr {
	r, _, _ := syscall.SyscallN(u.methods[method], append([]uintptr{uintptr(unsafe.Pointer(u))}, args...)...)
	return r
}

func (u *unknown) release() {
	if u != nil {
		u.call(2)
	}
}

func bad(hr uintptr) bool { return int32(hr) < 0 }

func createCOM(class, iface syscall.GUID) (*unknown, error) {
	var out *unknown
	hr, _, _ := ole32.NewProc("CoCreateInstance").Call(uintptr(unsafe.Pointer(&class)), 0, 23, uintptr(unsafe.Pointer(&iface)), uintptr(unsafe.Pointer(&out)))
	if bad(hr) || out == nil {
		return nil, syscall.Errno(uint32(hr))
	}
	return out, nil
}

func freeCOM(p *uint16) { ole32.NewProc("CoTaskMemFree").Call(uintptr(unsafe.Pointer(p))) }

// lockCOM gives this goroutine a thread of its own, ready for COM.
func lockCOM() {
	runtime.LockOSThread()
	ole32.NewProc("CoInitializeEx").Call(0, 2)
}

func diskFull(err error) bool {
	return errors.Is(err, syscall.Errno(112)) || errors.Is(err, syscall.Errno(39))
}
