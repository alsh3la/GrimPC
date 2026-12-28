package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

/* This side runs inside Windows Sandbox: it remembers how things were, opens the program, watches, and compares. */

const insideMost = 15 * time.Minute

func watched() []string {
	return []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramData"), os.Getenv("PUBLIC"), os.Getenv("USERPROFILE"),
		os.Getenv("SystemRoot"), `C:\Grim-none`}
}

// Windows itself writes here all the time.
var ownNoise = []string{`\windows\winsxs\`, `\windows\servicing\`, `\windows\logs\`, `\windows\prefetch\`, `\windows\softwaredistribution\`, `\windows\serviceprofiles\`,
	`\windows\system32\config\`, `\windows\system32\winevt\`, `\windows\system32\logfiles\`, `\windows\system32\wbem\`, `\windows\system32\sru\`, `\windows\system32\sleepstudy\`, `\windows\systemtemp\`,
	`\windows\apprepository\`, `\windows\appcompat\`, `\windows\inf\`, `\windows\assembly\`, `\windows\microsoft.net\`, `\microsoft\windows defender\`, `\microsoft\windows\apprepository\`, `\microsoft\windows\wer\`,
	`\microsoft\search\`, `\microsoft\diagnosis\`, `\usoshared\`, `\usoprivate\`, `\microsoft\windows\explorer\`, `\microsoft\windows\webcache`, `\microsoft\windows\notifications\`, `\microsoft\windows\inetcache\`,
	`\microsoft\windows\caches\`, `\microsoft\windows\recent\`, `\microsoft\cryptneturlcache\`, `\connecteddevicesplatform\`, `\appdata\local\packages\`, `ntuser.dat`, `usrclass.dat`, `\microsoft\clr_`,
	`startupprofiledata`, `\__psscriptpolicytest`, `\microsoft\edgeupdate\`, `\microsoft\network\downloader\`, `\appdata\local\grimpc\`}

func noise(p string) bool {
	low := strings.ToLower(p)
	for _, n := range ownNoise {
		if strings.Contains(low, n) {
			return true
		}
	}
	return false
}

func readFiles(skip ...string) map[string]stat {
	out := map[string]stat{}
	for _, root := range watched() {
		if root == "" {
			continue
		}
		filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				for _, s := range skip {
					if same(p, s) {
						return filepath.SkipDir
					}
				}
				if noise(p + `\`) {
					return filepath.SkipDir
				}
				return nil
			}
			if info, err := d.Info(); err == nil && !noise(p) {
				out[p] = stat{info.Size(), info.ModTime().UnixNano()}
			}
			return nil
		})
	}
	return out
}

var regNoise = []string{`\explorer\`, `\search\`, `\cloudstore`, `\contentdeliverymanager`, `\notifications\`, `\internet settings\`, `\shell\bags`, `\bagmru`, `\muicache`, `\sessioninfo`, `\activitydatamodel`,
	`\systemcertificates`, `\windows\currentversion\diagnostics`, `\windows\dwm`, `\onedrive`, `\edge`, `\input`, `\ctf\`, `\usage`, `\telemetry`, `\diagtrack`, `\windows defender\miscellaneous`, `\windows error reporting`, `\runnotification`}

func readRegistry() map[string]string {
	out := map[string]string{}
	var walk func(root syscall.Handle, label, path string, depth int)
	walk = func(root syscall.Handle, label, path string, depth int) {
		full := label + `\` + path
		low := strings.ToLower(full) + `\`
		for _, n := range regNoise {
			if strings.Contains(low, n) && !strings.Contains(low, `image file execution`) {
				return
			}
		}
		k, err := openKey(root, path, 0)
		if err != nil {
			return
		}
		defer k.close()
		for _, v := range k.values() {
			raw, kind := k.raw(v)
			value := ""
			switch kind {
			case syscall.REG_SZ, syscall.REG_EXPAND_SZ:
				value = text(raw)
			case syscall.REG_DWORD:
				n, _ := k.num(v)
				value = fmt.Sprint(n)
			default:
				value = fmt.Sprintf("%d bytes, %x", len(raw), raw[:min(len(raw), 16)])
			}
			if len(value) > 300 {
				value = value[:300]
			}
			out[full+`\`+first(v, "(default)")] = value
		}
		if depth > 0 {
			for _, sub := range k.keys() {
				walk(root, label, path+`\`+sub, depth-1)
			}
		}
	}
	walk(hkcu, "HKCU", "Software", 7)
	walk(hkcu, "HKCU", "Environment", 0)
	for _, p := range []string{`SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon`, `SOFTWARE\Microsoft\Windows NT\CurrentVersion\Image File Execution Options`, `SOFTWARE\Microsoft\Windows Defender`,
		`SOFTWARE\Policies`, `SOFTWARE\Microsoft\Windows\CurrentVersion\Policies`, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`, `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`} {
		walk(hklm, "HKLM", p, 5)
	}
	// Every other company's own keys.
	if k, err := openKey(hklm, "SOFTWARE", 0); err == nil {
		for _, sub := range k.keys() {
			switch strings.ToLower(sub) {
			case "microsoft", "classes", "policies", "wow6432node", "clients":
			default:
				walk(hklm, "HKLM", `SOFTWARE\`+sub, 5)
			}
		}
		k.close()
	}
	return out
}

type tcpRow struct {
	state, local, localPort, remote, remotePort, pid uint32
}

func connections() (out []tcpRow) {
	call := syscall.NewLazyDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")
	size := uint32(1 << 16)
	for range 4 {
		buf := make([]byte, size)
		r, _, _ := call.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0, 2, 5, 0)
		if r == 122 {
			continue
		}
		if r == 0 {
			n := *(*uint32)(unsafe.Pointer(&buf[0]))
			for i := uint32(0); i < n && int(4+(i+1)*24) <= len(buf); i++ {
				out = append(out, *(*tcpRow)(unsafe.Pointer(&buf[4+i*24])))
			}
		}
		return
	}
	return
}

func askNames() map[string]string {
	out := map[string]string{}
	ctx, stop := context.WithTimeout(context.Background(), 20*time.Second)
	defer stop()
	raw, _ := powershell(ctx, `[Console]::Write((ConvertTo-Json @(Get-DnsClientCache | Where-Object {$_.Data} | ForEach-Object {[pscustomobject]@{name=[string]$_.Entry;data=[string]$_.Data}}) -Compress))`)
	var list []struct{ Name, Data string }
	json.Unmarshal([]byte(strings.TrimPrefix(string(raw), "\ufeff")), &list)
	for _, e := range list {
		out[e.Data] = e.Name
	}
	return out
}

func autostart() *Snapshot {
	x := &Snapshot{Sections: map[string]map[string]Item{"startup": startup(), "services": services()}, Failed: map[string]string{}}
	slow, err := askWindows()
	if x.Sections["tasks"] = slow["tasks"]; err != nil {
		x.Failed["tasks"] = err.Error()
	}
	return x
}

// inside is the whole visit. out holds report.json, and gets stop.txt from the other side when the person is done.
func inside(out, target string) {
	r := &Report{State: "preparing", Started: time.Now()}
	write := func() {
		r.Seen = time.Now()
		r.Seconds = int(time.Since(r.Started).Seconds())
		raw, _ := json.Marshal(r)
		tmp := filepath.Join(out, "report.tmp")
		if os.WriteFile(tmp, raw, 0o600) == nil {
			os.Rename(tmp, filepath.Join(out, "report.json"))
		}
	}
	write()
	name := filepath.Base(target)
	work := filepath.Join(os.Getenv("USERPROFILE"), "Desktop", name)
	if raw, err := os.ReadFile(target); err != nil || os.WriteFile(work, raw, 0o700) != nil {
		r.State, r.Error = "failed", "The program couldn't be copied into the sandbox."
		write()
		return
	}
	me := uint32(os.Getpid())
	auto, files, registry := autostart(), readFiles(out), readRegistry()
	r.State, r.Started = "running", time.Now()
	write()

	known := map[uint32]bool{} // was there before
	for _, p := range processes() {
		known[p.pid] = true
	}
	file, args := work, ""
	switch strings.ToLower(filepath.Ext(work)) {
	case ".msi":
		file, args = "msiexec.exe", `/i "`+work+`"`
	case ".ps1":
		file, args = "powershell.exe", `-ExecutionPolicy Bypass -File "`+work+`"`
	}
	if err := shellOpen(file, args); err != nil {
		r.State, r.Error = "failed", "It couldn't be opened: "+err.Error()
		write()
		return
	}
	names, seen, contacts := map[uint32]string{}, map[string]bool{}, map[string]bool{}
	mine := map[uint32]bool{} // from the program, or started since
	empty := 0
	nameNow := func(pid uint32) string {
		if names[pid] == "" {
			if p := processPath(pid); p != "" {
				names[pid] = filepath.Base(p)
			}
		}
		return names[pid]
	}
	look := func() {
		for _, c := range connections() {
			ip := net.IPv4(byte(c.remote), byte(c.remote>>8), byte(c.remote>>16), byte(c.remote>>24))
			if known[c.pid] || c.pid == me || windowsOwn[strings.ToLower(nameNow(c.pid))] || ip.IsLoopback() || ip.IsUnspecified() {
				continue
			}
			port := int(c.remotePort&0xFF)<<8 | int(c.remotePort>>8&0xFF)
			if key := fmt.Sprint(ip, port, nameNow(c.pid)); !contacts[key] {
				contacts[key] = true
				r.Contacts = append(r.Contacts, Contact{"", ip.String(), port, nameNow(c.pid)})
			}
		}
	}
	stop := filepath.Join(out, "stop.txt")
	for tick := 0; time.Since(r.Started) < insideMost; tick++ {
		// Connections can be over in a blink, so they are looked at more often than the rest.
		if tick%6 != 0 {
			look()
			time.Sleep(40 * time.Millisecond)
			continue
		}
		alive := 0
		for _, p := range processes() {
			if known[p.pid] || p.pid == me || p.parent == me {
				continue
			}
			if !mine[p.pid] {
				mine[p.pid] = true
				names[p.pid] = p.name
				path := processPath(p.pid)
				if low := strings.ToLower(p.name); !seen[low+path] && !windowsOwn[low] {
					seen[low+path] = true
					r.Processes = append(r.Processes, Process{p.name, path})
				}
			}
			if !windowsOwn[strings.ToLower(p.name)] {
				alive++
			}
		}
		look()
		if tick%48 == 0 {
			write()
		}
		if alive == 0 {
			empty++
		} else {
			empty = 0
		}
		if _, err := os.Stat(stop); err == nil || empty > 40 { // asked to, or everything it opened has closed for 10 s
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	r.State = "reading"
	write()
	host := askNames()
	for i := range r.Contacts {
		r.Contacts[i].Host = host[r.Contacts[i].Address]
	}
	r.Files = compareFiles(files, readFiles(out))
	kept := r.Files[:0]
	for _, f := range r.Files {
		if !same(f.Path, work) {
			kept = append(kept, f)
		}
	}
	if r.Files = kept; len(r.Files) > 3000 {
		r.Cut = len(r.Files) - 3000
		r.Files = r.Files[:3000]
	}
	if r.Registry = compareValues(registry, readRegistry()); len(r.Registry) > 2000 {
		r.Registry = r.Registry[:2000]
	}
	r.Startup = compare(auto, autostart())
	r.judge()
	r.State = "done"
	write()
}

// Parts of Windows that start on their own.
var windowsOwn = map[string]bool{"svchost.exe": true, "conhost.exe": true, "openconsole.exe": true, "windowsterminal.exe": true, "dllhost.exe": true, "runtimebroker.exe": true, "backgroundtaskhost.exe": true, "searchhost.exe": true, "searchprotocolhost.exe": true,
	"searchfilterhost.exe": true, "smartscreen.exe": true, "wmiprvse.exe": true, "taskhostw.exe": true, "ctfmon.exe": true, "sppsvc.exe": true, "trustedinstaller.exe": true, "tiworker.exe": true, "msedgewebview2.exe": true,
	"consent.exe": true, "werfault.exe": true, "applicationframehost.exe": true, "startmenuexperiencehost.exe": true, "shellexperiencehost.exe": true, "securityhealthservice.exe": true, "msmpeng.exe": true, "mpcmdrun.exe": true, "compattelrunner.exe": true, "useroobebroker.exe": true}

/* On the PC itself. */

func sandboxReady() bool { return exists(systemExe("WindowsSandbox.exe")) }

func windowsEdition() (name string, can bool) {
	id, _, _ := readValue(hklm, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, "EditionID")
	low := strings.ToLower(id)
	return id, strings.HasPrefix(low, "professional") || strings.HasPrefix(low, "enterprise") || strings.HasPrefix(low, "education")
}

func openSandbox(file string) error {
	return exec.Command(systemExe("WindowsSandbox.exe"), file).Start()
}

// askSigner lets Windows check the signature, and reads what the file says about itself and where it was downloaded.
func askSigner(l *Look) {
	ctx, stop := context.WithTimeout(context.Background(), time.Minute)
	defer stop()
	raw, err := powershell(ctx, `$p=$env:GRIM_FILE
$s=Get-AuthenticodeSignature -LiteralPath $p
$v=(Get-Item -LiteralPath $p -Force).VersionInfo
$z=Get-Content -LiteralPath $p -Stream Zone.Identifier
$who=''
if($s.SignerCertificate){$who=$s.SignerCertificate.GetNameInfo([Security.Cryptography.X509Certificates.X509NameType]::SimpleName,$false)}
[Console]::Write((ConvertTo-Json @{status=[string]$s.Status;who=[string]$who;product=[string]$v.ProductName;company=[string]$v.CompanyName;version=[string]$v.ProductVersion;zone=[string]($z -join [char]10)} -Compress))`, "GRIM_FILE="+l.Path)
	var a struct{ Status, Who, Product, Company, Version, Zone string }
	if err != nil || json.Unmarshal([]byte(strings.TrimPrefix(string(raw), "\ufeff")), &a) != nil {
		return
	}
	l.Product, l.Company, l.Version = a.Product, a.Company, a.Version
	for _, name := range []string{"ReferrerUrl=", "HostUrl="} {
		for _, line := range strings.Split(a.Zone, "\n") {
			if u, ok := strings.CutPrefix(strings.TrimSpace(line), name); ok && l.From == "" && strings.HasPrefix(u, "http") {
				l.From = u
			}
		}
	}
	if status := a.Status; l.Kind != "File" && l.Kind != "Zip archive" {
		if status == "UnknownError" && a.Who == "" {
			status = "NotSigned"
		}
		l.signature(status, a.Who)
	}
}
