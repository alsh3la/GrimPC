package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// collect reads everything. A part that fails is marked, so it isn't taken for "all of it was removed".
func collect(why string) *Snapshot {
	x := &Snapshot{At: time.Now(), Why: why, Sections: map[string]map[string]Item{}, Failed: map[string]string{}}
	add := func(name string, f facts, err error) {
		if err != nil {
			x.Failed[name] = err.Error()
			return
		}
		x.Sections[name] = f
	}
	add("programs", programs(), nil)
	add("startup", startup(), nil)
	add("services", services(), nil)
	add("power", power(), nil)
	add("display", display(), nil)
	add("network", network(), nil)
	sound, err := soundFacts()
	add("sound", sound, err)
	slow, err := askWindows()
	for _, name := range []string{"drivers", "tasks", "updates"} {
		add(name, slow[name], err)
	}
	system := systemFacts()
	for k, v := range slow["system"] {
		system[k] = v
	}
	add("system", system, err)
	return x
}

func programs() facts {
	out := facts{}
	const path = `Software\Microsoft\Windows\CurrentVersion\Uninstall`
	for _, at := range []struct {
		root syscall.Handle
		view uint32
		name string
	}{{hklm, 0, "pc"}, {hklm, wow, "pc32"}, {hkcu, 0, "me"}} {
		all, err := openKey(at.root, path, at.view)
		if err != nil {
			continue
		}
		for _, id := range all.keys() {
			k, err := openKey(at.root, path+`\`+id, at.view)
			if err != nil {
				continue
			}
			name := k.str("DisplayName")
			hidden, _ := k.num("SystemComponent")
			if name != "" && hidden != 1 && k.str("ParentKeyName") == "" {
				out[at.name+"|"+id] = Item{Name: name, Value: first(k.str("DisplayVersion"), "installed"), Detail: k.str("Publisher")}
			}
			k.close()
		}
		all.close()
	}
	return out
}

/* Programs that start with Windows. */

const (
	runPath      = `Software\Microsoft\Windows\CurrentVersion\Run`
	approvedPath = `Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\`
)

type startItem struct {
	Command string `json:"command"`
	Expand  bool   `json:"expand,omitempty"`
	Off     bool   `json:"off,omitempty"`
}

type startPlace struct {
	id       string
	root     syscall.Handle
	view     uint32
	approved string
}

var startPlaces = []startPlace{{"me|run", hkcu, 0, "Run"}, {"pc|run", hklm, 0, "Run"}, {"pc|run32", hklm, wow, "Run32"}}

func startFolders() map[string]string {
	const menu = `Microsoft\Windows\Start Menu\Programs\Startup`
	return map[string]string{"me|folder": filepath.Join(os.Getenv("APPDATA"), menu), "pc|folder": filepath.Join(os.Getenv("ProgramData"), menu)}
}

func turnedOff(root syscall.Handle, kind, name string) bool {
	k, err := openKey(root, approvedPath+kind, 0)
	if err != nil {
		return false
	}
	defer k.close()
	raw, _ := k.raw(name)
	return len(raw) > 0 && raw[0]&1 == 1
}

func startFact(name string, s startItem) Item {
	raw, _ := json.Marshal(s)
	value := s.Command
	if s.Off {
		value = "Off: " + value
	}
	return Item{Name: name, Value: value, Raw: string(raw)}
}

func startup() facts {
	out := facts{}
	for _, p := range startPlaces {
		k, err := openKey(p.root, runPath, p.view)
		if err != nil {
			continue
		}
		for _, name := range k.values() {
			raw, kind := k.raw(name)
			out[p.id+"|"+name] = startFact(first(name, "(no name)"), startItem{text(raw), kind == syscall.REG_EXPAND_SZ, turnedOff(p.root, p.approved, name)})
		}
		k.close()
	}
	for id, dir := range startFolders() {
		root := syscall.Handle(hkcu)
		if id == "pc|folder" {
			root = hklm
		}
		list, _ := os.ReadDir(dir)
		for _, f := range list {
			if !strings.EqualFold(f.Name(), "desktop.ini") {
				out[id+"|"+f.Name()] = startFact(strings.TrimSuffix(f.Name(), filepath.Ext(f.Name())), startItem{filepath.Join(dir, f.Name()), false, turnedOff(root, "StartupFolder", f.Name())})
			}
		}
	}
	return out
}

// approve turns a startup entry on or off the way Task Manager does; the entry itself stays.
func approve(root syscall.Handle, kind, name string, on bool) error {
	data := make([]byte, 12)
	data[0] = 2
	if !on {
		data[0] = 3
	}
	return writeValue(root, approvedPath+kind, 0, name, syscall.REG_BINARY, data)
}

func undoStartup(c Change, was *Item) error {
	parts := strings.SplitN(c.Key, "|", 3)
	if len(parts) != 3 {
		return errOdd
	}
	root, name := syscall.Handle(hkcu), parts[2]
	if parts[0] == "pc" {
		root = hklm
	}
	kind := map[string]string{"run": "Run", "run32": "Run32", "folder": "StartupFolder"}[parts[1]]
	if kind == "" {
		return errOdd
	}
	if c.Kind == "added" {
		return approve(root, kind, name, false)
	}
	var s startItem
	if was == nil || json.Unmarshal([]byte(was.Raw), &s) != nil {
		return errOdd
	}
	if parts[1] != "folder" {
		view, reg := uint32(0), uint32(syscall.REG_SZ)
		if parts[1] == "run32" {
			view = wow
		}
		if s.Expand {
			reg = syscall.REG_EXPAND_SZ
		}
		if err := writeValue(root, runPath, view, name, reg, wideBytes(s.Command)); err != nil {
			return err
		}
	}
	return approve(root, kind, name, !s.Off)
}

/* Services, and drivers programs bring with them. */

var startTypes = map[uint32]string{0: "At boot", 1: "With Windows", 2: "Automatic", 3: "When needed", 4: "Off"}
var perUser = regexp.MustCompile(`_[0-9a-f]{4,}$`)

const servicePath = `SYSTEM\CurrentControlSet\Services`

func services() facts {
	out := facts{}
	all, err := openKey(hklm, servicePath, 0)
	if err != nil {
		return out
	}
	defer all.close()
	for _, id := range all.keys() {
		k, err := openKey(hklm, servicePath+`\`+id, 0)
		if err != nil {
			continue
		}
		kind, ok := k.num("Type")
		start, has := k.num("Start")
		if ok && has && !perUser.MatchString(id) {
			value := startTypes[start]
			if late, _ := k.num("DelayedAutostart"); start == 2 && late == 1 {
				value = "Automatic, later"
			}
			detail := k.str("ImagePath")
			if kind&0x30 == 0 {
				detail = "Driver: " + detail
			}
			out[id] = Item{Name: first(k.label("DisplayName"), id), Value: value, Detail: detail, Raw: fmt.Sprint(start)}
		}
		k.close()
	}
	return out
}

func undoService(c Change, was *Item) error {
	if was == nil || strings.ContainsAny(c.Key, `\/`) || len(was.Raw) != 1 || was.Raw[0] < '0' || was.Raw[0] > '4' {
		return errOdd
	}
	manager, _, err := advapi32.NewProc("OpenSCManagerW").Call(0, 0, 1)
	if manager == 0 {
		return err
	}
	closeHandle := advapi32.NewProc("CloseServiceHandle")
	defer closeHandle.Call(manager)
	service, _, err := advapi32.NewProc("OpenServiceW").Call(manager, ptr(c.Key), 2)
	if service == 0 {
		return err
	}
	defer closeHandle.Call(service)
	const same = 0xFFFFFFFF
	if r, _, err := advapi32.NewProc("ChangeServiceConfigW").Call(service, same, uintptr(was.Raw[0]-'0'), same, 0, 0, 0, 0, 0, 0, 0); r == 0 {
		return err
	}
	late := uint32(0)
	if was.Value == "Automatic, later" {
		late = 1
	}
	if was.Raw == "2" {
		advapi32.NewProc("ChangeServiceConfig2W").Call(service, 3, uintptr(unsafe.Pointer(&late)))
	}
	return nil
}

/* Power. */

type powerSetting struct {
	id, name   string
	group, set syscall.GUID
	show       func(uint32) string
}

func minutes(v uint32) string {
	if v == 0 {
		return "Never"
	}
	if v%60 == 0 {
		return fmt.Sprintf("%d min", v/60)
	}
	return fmt.Sprintf("%d s", v)
}
func percent(v uint32) string { return fmt.Sprintf("%d%%", v) }
func choice(names ...string) func(uint32) string {
	return func(v uint32) string {
		if int(v) < len(names) {
			return names[v]
		}
		return fmt.Sprint(v)
	}
}

func guid(a uint32, b, c uint16, d ...byte) (g syscall.GUID) {
	g.Data1, g.Data2, g.Data3 = a, b, c
	copy(g.Data4[:], d)
	return
}

var (
	powerSleep = guid(0x238C9FA8, 0x0AAD, 0x41ED, 0x83, 0xF4, 0x97, 0xBE, 0x24, 0x2C, 0x8F, 0x20)
	powerVideo = guid(0x7516B95F, 0xF776, 0x4464, 0x8C, 0x53, 0x06, 0x16, 0x7F, 0x40, 0xCC, 0x99)
	powerCPU   = guid(0x54533251, 0x82BE, 0x4824, 0x96, 0xC1, 0x47, 0xB6, 0x0B, 0x74, 0x0D, 0x00)
	powerUSB   = guid(0x2A737441, 0x1930, 0x4402, 0x8D, 0x77, 0xB2, 0xBE, 0xBB, 0xA3, 0x08, 0xA3)
	powerPCI   = guid(0x501A4D13, 0x42AF, 0x4429, 0x9F, 0xD1, 0xA8, 0x21, 0x8C, 0x26, 0x8E, 0x20)
)

var powerSettings = []powerSetting{
	{"sleep", "Sleep after", powerSleep, guid(0x29F6C1DB, 0x86DA, 0x48C5, 0x9F, 0xDB, 0xF2, 0xB6, 0x7B, 0x1F, 0x44, 0xDA), minutes},
	{"hibernate", "Hibernate after", powerSleep, guid(0x9D7815A6, 0x7EE4, 0x497E, 0x88, 0x88, 0x51, 0x5A, 0x05, 0xF0, 0x23, 0x64), minutes},
	{"screen", "Turn the screen off after", powerVideo, guid(0x3C0BC021, 0xC8A8, 0x4E07, 0xA9, 0x73, 0x6B, 0x14, 0xCB, 0xCB, 0x2B, 0x7E), minutes},
	{"cpumin", "Lowest processor speed", powerCPU, guid(0x893DEE8E, 0x2BEF, 0x41E0, 0x89, 0xC6, 0xB5, 0x5D, 0x09, 0x29, 0x96, 0x4C), percent},
	{"cpumax", "Highest processor speed", powerCPU, guid(0xBC5038F7, 0x23E0, 0x4960, 0x96, 0xDA, 0x33, 0xAB, 0xAF, 0x59, 0x35, 0xEC), percent},
	{"usb", "USB devices may sleep", powerUSB, guid(0x48E6B7A6, 0x50F5, 0x4782, 0xA5, 0xD4, 0x53, 0xBB, 0x8F, 0x07, 0xE2, 0x26), choice("No", "Yes")},
	{"pci", "PCI Express power saving", powerPCI, guid(0xEE12F906, 0xD277, 0x404B, 0xB6, 0xDA, 0xE5, 0xFA, 0x1A, 0x57, 0x6D, 0xF5), choice("Off", "Some", "Most")},
}

func activePlan() (syscall.GUID, bool) {
	var p *syscall.GUID
	if r, _, _ := powrprof.NewProc("PowerGetActiveScheme").Call(0, uintptr(unsafe.Pointer(&p))); r != 0 || p == nil {
		return syscall.GUID{}, false
	}
	g := *p
	syscall.LocalFree(syscall.Handle(unsafe.Pointer(p)))
	return g, true
}

func guidText(g syscall.GUID) string {
	return fmt.Sprintf("%08x-%04x-%04x-%x-%x", g.Data1, g.Data2, g.Data3, g.Data4[:2], g.Data4[2:])
}

func power() facts {
	out := facts{}
	plan, ok := activePlan()
	if !ok {
		return out
	}
	buf := make([]uint16, 256)
	n := uint32(len(buf) * 2)
	powrprof.NewProc("PowerReadFriendlyName").Call(0, uintptr(unsafe.Pointer(&plan)), 0, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)))
	out["plan"] = Item{Name: "Power plan", Value: first(syscall.UTF16ToString(buf), guidText(plan)), Raw: guidText(plan)}
	for _, s := range powerSettings {
		var v uint32
		if r, _, _ := powrprof.NewProc("PowerReadACValueIndex").Call(0, uintptr(unsafe.Pointer(&plan)), uintptr(unsafe.Pointer(&s.group)), uintptr(unsafe.Pointer(&s.set)), uintptr(unsafe.Pointer(&v))); r == 0 {
			out[s.id] = Item{Name: s.name, Value: s.show(v), Raw: fmt.Sprint(v)}
		}
	}
	return out
}

func undoPower(c Change, was *Item) error {
	if was == nil {
		return errOdd
	}
	setPlan := powrprof.NewProc("PowerSetActiveScheme")
	if c.Key == "plan" {
		var g syscall.GUID
		if hr, _, _ := ole32.NewProc("CLSIDFromString").Call(ptr("{"+was.Raw+"}"), uintptr(unsafe.Pointer(&g))); bad(hr) {
			return errOdd
		}
		if r, _, _ := setPlan.Call(0, uintptr(unsafe.Pointer(&g))); r != 0 {
			return errors.New("That power plan isn't on this PC anymore.")
		}
		return nil
	}
	plan, ok := activePlan()
	var v uint32
	if _, err := fmt.Sscan(was.Raw, &v); err != nil || !ok {
		return errOdd
	}
	for _, s := range powerSettings {
		if s.id == c.Key {
			if r, _, _ := powrprof.NewProc("PowerWriteACValueIndex").Call(0, uintptr(unsafe.Pointer(&plan)), uintptr(unsafe.Pointer(&s.group)), uintptr(unsafe.Pointer(&s.set)), uintptr(v)); r != 0 {
				return syscall.Errno(r)
			}
			setPlan.Call(0, uintptr(unsafe.Pointer(&plan)))
			return nil
		}
	}
	return errOdd
}

/* Screens. */

type displayDevice struct {
	size    uint32
	name    [32]uint16
	text    [128]uint16
	flags   uint32
	id, key [128]uint16
}

type devMode struct {
	name                                [32]uint16
	spec, driver, size, extra           uint16
	fields                              uint32
	x, y                                int32
	orientation, fixed                  uint32
	color, duplex, yres, ttopt, collate int16
	form                                [32]uint16
	logPixels                           uint16
	bits, width, height, flags, hz      uint32
	icm                                 [8]uint32
}

func screens() (out []string) {
	for i := uintptr(0); ; i++ {
		d := displayDevice{}
		d.size = uint32(unsafe.Sizeof(d))
		if r, _, _ := user32.NewProc("EnumDisplayDevicesW").Call(0, i, uintptr(unsafe.Pointer(&d)), 0); r == 0 {
			return
		}
		if d.flags&1 != 0 {
			out = append(out, syscall.UTF16ToString(d.name[:]))
		}
	}
}

func monitorName(screen string) string {
	d := displayDevice{}
	d.size = uint32(unsafe.Sizeof(d))
	user32.NewProc("EnumDisplayDevicesW").Call(ptr(screen), 0, uintptr(unsafe.Pointer(&d)), 0)
	return syscall.UTF16ToString(d.text[:])
}

func display() facts {
	out := facts{}
	for _, s := range screens() {
		m := devMode{}
		m.size = uint16(unsafe.Sizeof(m))
		if r, _, _ := user32.NewProc("EnumDisplaySettingsW").Call(ptr(s), 0xFFFFFFFF, uintptr(unsafe.Pointer(&m))); r != 0 {
			name := first(monitorName(s), "Screen")
			out[s] = Item{Name: name, Value: fmt.Sprintf("%d × %d at %d Hz", m.width, m.height, m.hz), Detail: strings.TrimLeft(s, `\.`)}
		}
	}
	return out
}

/* Network and system settings that break things quietly. */

func readValue(root syscall.Handle, path, name string) (string, uint32, bool) {
	k, err := openKey(root, path, 0)
	if err != nil {
		return "", 0, false
	}
	defer k.close()
	n, ok := k.num(name)
	return k.str(name), n, ok
}

func network() facts {
	out := facts{}
	const internet = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`
	server, _, _ := readValue(hkcu, internet, "ProxyServer")
	_, on, _ := readValue(hkcu, internet, "ProxyEnable")
	value := "Off"
	if on == 1 {
		value = server
	}
	out["proxy"] = Item{Name: "Proxy", Value: value}
	script, _, _ := readValue(hkcu, internet, "AutoConfigURL")
	out["proxyscript"] = Item{Name: "Proxy script", Value: first(script, "None")}
	hosts, _ := os.ReadFile(systemExe(`drivers\etc\hosts`))
	for _, line := range strings.Split(string(hosts), "\n") {
		line, _, _ = strings.Cut(line, "#")
		if f := strings.Fields(line); len(f) > 1 {
			line = strings.Join(f, " ")
			out["hosts|"+line] = Item{Name: strings.Join(f[1:], " "), Value: "goes to " + f[0], Detail: "Line in the hosts file"}
		}
	}
	return out
}

func systemFacts() facts {
	out := facts{}
	const version = `SOFTWARE\Microsoft\Windows NT\CurrentVersion`
	build, _, _ := readValue(hklm, version, "CurrentBuildNumber")
	_, patch, _ := readValue(hklm, version, "UBR")
	release, _, _ := readValue(hklm, version, "DisplayVersion")
	out["windows"] = Item{Name: "Windows version", Value: strings.TrimSpace(fmt.Sprintf("%s build %s.%d", release, build, patch))}
	_, mode, ok := readValue(hklm, `SYSTEM\CurrentControlSet\Control\GraphicsDrivers`, "HwSchMode")
	if ok {
		out["hags"] = Item{Name: "Hardware GPU scheduling", Value: map[bool]string{true: "On", false: "Off"}[mode == 2]}
	}
	_, game, ok := readValue(hkcu, `Software\Microsoft\GameBar`, "AutoGameModeEnabled")
	out["gamemode"] = Item{Name: "Game Mode", Value: map[bool]string{true: "Off", false: "On"}[ok && game == 0]}
	_, dvr, ok := readValue(hkcu, `System\GameConfigStore`, "GameDVR_Enabled")
	if ok {
		out["gamedvr"] = Item{Name: "Xbox recording", Value: map[bool]string{true: "On", false: "Off"}[dvr == 1]}
	}
	for id, root := range map[string]syscall.Handle{"me": hkcu, "pc": hklm} {
		path := map[string]string{"me": "Environment", "pc": `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`}[id]
		all, _, _ := readValue(root, path, "Path")
		for _, p := range strings.Split(all, ";") {
			if p = strings.TrimSpace(p); p != "" {
				out["path|"+id+"|"+strings.ToLower(p)] = Item{Name: p, Value: "in PATH"}
			}
		}
	}
	return out
}

/* What only Windows Management knows; slow, so it is asked once for everything. */

const question = `
$o=@{}
$o.drivers=@(Get-CimInstance Win32_PnPSignedDriver | Where-Object {$_.DeviceName -and $_.DriverVersion} | ForEach-Object {[pscustomobject]@{id=[string]$_.DeviceID;name=[string]$_.DeviceName;version=[string]$_.DriverVersion;by=[string]$_.DriverProviderName}})
$o.tasks=@(Get-ScheduledTask | Where-Object {$_.TaskPath -notlike '\Microsoft\*'} | ForEach-Object {[pscustomobject]@{path=[string]$_.TaskPath;name=[string]$_.TaskName;on=($_.State -ne 'Disabled');runs=[string](($_.Actions | ForEach-Object {("$($_.Execute) $($_.Arguments)").Trim()}) -join '; ')}})
$o.updates=@(Get-CimInstance Win32_QuickFixEngineering | ForEach-Object {[pscustomobject]@{id=[string]$_.HotFixID;kind=[string]$_.Description}})
$b=Get-CimInstance Win32_BIOS
$o.bios=[string]$b.SMBIOSBIOSVersion
$o.memory=@(Get-CimInstance Win32_PhysicalMemory | ForEach-Object {[pscustomobject]@{at=[string]$_.DeviceLocator;gb=[int]($_.Capacity/1GB);speed=[int]$_.ConfiguredClockSpeed}})
$o.secure=[string](Get-ItemProperty 'HKLM:\SYSTEM\CurrentControlSet\Control\SecureBoot\State').UEFISecureBootEnabled
[Console]::Write((ConvertTo-Json $o -Depth 4 -Compress))`

func askWindows() (map[string]facts, error) {
	ctx, stop := context.WithTimeout(context.Background(), 3*time.Minute)
	defer stop()
	raw, err := powershell(ctx, question)
	if err != nil {
		return map[string]facts{}, err
	}
	return readAnswer(raw)
}

func readAnswer(raw []byte) (map[string]facts, error) {
	var a struct {
		Drivers []struct{ ID, Name, Version, By string }
		Tasks   []struct {
			Path, Name, Runs string
			On               bool
		}
		Updates []struct{ ID, Kind string }
		Bios    string
		Memory  []struct {
			At        string
			GB, Speed int
		}
		Secure string
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(string(raw), "\ufeff")), &a); err != nil {
		return map[string]facts{}, err
	}
	if len(a.Drivers) == 0 && len(a.Tasks) == 0 {
		return map[string]facts{}, errors.New("Windows gave no answer")
	}
	out := map[string]facts{"drivers": {}, "tasks": {}, "updates": {}, "system": {}}
	for _, d := range a.Drivers {
		out["drivers"][d.ID] = Item{Name: d.Name, Value: d.Version, Detail: d.By}
	}
	for _, t := range a.Tasks {
		value, raw := t.Runs, "on"
		if !t.On {
			value, raw = "Off: "+value, "off"
		}
		out["tasks"][t.Path+t.Name] = Item{Name: t.Name, Value: value, Detail: t.Path, Raw: raw}
	}
	for _, u := range a.Updates {
		out["updates"][u.ID] = Item{Name: u.ID, Value: first(u.Kind, "Update")}
	}
	if a.Bios != "" {
		out["system"]["bios"] = Item{Name: "BIOS version", Value: a.Bios}
	}
	if a.Secure != "" {
		out["system"]["secureboot"] = Item{Name: "Secure Boot", Value: map[bool]string{true: "On", false: "Off"}[a.Secure == "1"]}
	}
	var sticks []string
	for _, m := range a.Memory {
		sticks = append(sticks, fmt.Sprintf("%d GB at %d MT/s", m.GB, m.Speed))
	}
	if sort.Strings(sticks); sticks != nil {
		out["system"]["memory"] = Item{Name: "Memory", Value: strings.Join(sticks, ", ")}
	}
	return out, nil
}

func undoTask(c Change, was *Item) error {
	// Only turning it on or off is put back; a changed command is the program's own business.
	on := c.Kind != "added" && was != nil && was.Raw == "on"
	i := strings.LastIndex(c.Key, `\`)
	if i < 0 {
		return errOdd
	}
	ctx, stop := context.WithTimeout(context.Background(), time.Minute)
	defer stop()
	verb := "Disable"
	if on {
		verb = "Enable"
	}
	out, err := powershell(ctx, `$ErrorActionPreference='Stop'; try { `+verb+`-ScheduledTask -TaskPath $env:GRIM_PATH -TaskName $env:GRIM_NAME | Out-Null; [Console]::Write('ok') } catch { [Console]::Write($_.Exception.Message) }`, "GRIM_PATH="+c.Key[:i+1], "GRIM_NAME="+c.Key[i+1:])
	if err == nil && string(out) != "ok" {
		err = errors.New(strings.TrimSpace(string(out)))
	}
	return err
}

var errOdd = errors.New("This can't be put back from here.")

// sectionNow reads one section again, to be sure about what is there right before changing it.
func sectionNow(name string) facts {
	switch name {
	case "startup":
		return startup()
	case "services":
		return services()
	case "power":
		return power()
	case "sound":
		f, _ := soundFacts()
		return f
	case "tasks":
		f, _ := askWindows()
		return f["tasks"]
	}
	return nil
}

func putBack(c Change, was *Item) error {
	switch c.Section {
	case "startup":
		return undoStartup(c, was)
	case "services":
		return undoService(c, was)
	case "power":
		return undoPower(c, was)
	case "tasks":
		return undoTask(c, was)
	case "sound":
		return undoSound(c, was)
	}
	return errOdd
}
