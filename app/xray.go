package main

import (
	"bytes"
	"crypto/sha256"
	"debug/pe"
	"encoding/hex"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

/* Program X-ray, first half: what a file says about itself, without running it. None of this proves a program safe;
   it says what it is, who signed it, where it came from and what it is able to do. */

type Finding struct {
	Level string `json:"level"` // look, note, good
	Title string `json:"title"`
	Text  string `json:"text,omitempty"`
}

type Look struct {
	Path     string    `json:"path"`
	Name     string    `json:"name"`
	Size     int64     `json:"size"`
	SHA256   string    `json:"sha256"`
	Kind     string    `json:"kind"`
	Signed   string    `json:"signed"` // valid, broken, none, unknown
	Signer   string    `json:"signer,omitempty"`
	Product  string    `json:"product,omitempty"`
	Company  string    `json:"company,omitempty"`
	Version  string    `json:"version,omitempty"`
	From     string    `json:"from,omitempty"` // the page it was downloaded from
	Findings []Finding `json:"findings"`
	Able     []Finding `json:"able"`
}

// What the Windows functions a program asks for let it do.
var abilities = []struct {
	level, title, text string
	needs              []string // any of these
}{
	{"look", "Can reach into other programs", "Used by cheats, overlays, debuggers and some malware.", []string{"writeprocessmemory", "createremotethread", "ntcreatethreadex", "queueuserapc"}},
	{"look", "Can listen to the keyboard everywhere", "Normal for hotkey and gaming tools.", []string{"setwindowshookexw", "setwindowshookexa", "getasynckeystate", "registerrawinputdevices"}},
	{"note", "Can go online", "", []string{"wsastartup", "winhttpopen", "internetopenw", "internetopena", "urldownloadtofilew", "wsaconnect", "socket", "connect"}},
	{"note", "Can install services or drivers", "", []string{"createservicew", "createservicea", "ntloaddriver"}},
	{"note", "Can read the screen", "", []string{"bitblt", "printwindow"}},
	{"note", "Can read the clipboard", "", []string{"getclipboarddata"}},
	{"note", "Can change the registry", "", []string{"regsetvalueexw", "regsetvalueexa", "regcreatekeyexw"}},
	{"note", "Can start other programs", "", []string{"createprocessw", "createprocessa", "shellexecutew", "shellexecuteexw", "winexec"}},
}

const readAtMost = 64 << 20

func examine(path string) (*Look, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%s is a folder", info.Name())
	}
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil {
		return nil, err
	}
	l := &Look{Path: path, Name: info.Name(), Size: info.Size(), SHA256: hex.EncodeToString(sum.Sum(nil)), Signed: "unknown", Findings: []Finding{}, Able: []Finding{}}
	head := make([]byte, min(info.Size(), readAtMost))
	n, _ := f.ReadAt(head, 0)
	head = head[:n]
	l.Kind = kindOf(l.Name, head)
	if p, err := pe.NewFile(f); err == nil {
		l.program(p, head)
		p.Close()
	}
	l.names()
	return l, nil
}

func kindOf(name string, head []byte) string {
	ext := strings.ToLower(filepath.Ext(name))
	switch {
	case bytes.HasPrefix(head, []byte("MZ")):
		if ext == ".dll" {
			return "Library (DLL)"
		}
		if ext == ".sys" {
			return "Driver"
		}
		return "Windows program"
	case bytes.HasPrefix(head, []byte("\xD0\xCF\x11\xE0")) && ext == ".msi":
		return "Windows installer (MSI)"
	case bytes.HasPrefix(head, []byte("PK")):
		return "Zip archive"
	}
	switch ext {
	case ".bat", ".cmd", ".ps1", ".vbs", ".js", ".reg", ".hta", ".wsf":
		return "Script"
	}
	return "File"
}

func (l *Look) find(level, title, text string) {
	l.Findings = append(l.Findings, Finding{level, title, text})
}

func (l *Look) program(p *pe.File, head []byte) {
	names := map[string]bool{}
	list, _ := p.ImportedSymbols()
	for _, s := range list {
		fn, _, _ := strings.Cut(s, ":")
		names[strings.ToLower(fn)] = true
	}
	for _, a := range abilities {
		for _, fn := range a.needs {
			if names[fn] {
				l.Able = append(l.Able, Finding{a.level, a.title, a.text})
				break
			}
		}
	}
	dotnet := false
	switch h := p.OptionalHeader.(type) {
	case *pe.OptionalHeader64:
		dotnet = h.NumberOfRvaAndSizes > 14 && h.DataDirectory[14].Size > 0
	case *pe.OptionalHeader32:
		dotnet = h.NumberOfRvaAndSizes > 14 && h.DataDirectory[14].Size > 0
	}
	if dotnet {
		l.find("note", "Made with .NET", "What it is able to do can't be read from its function list, so that list is short.")
	}
	has := func(s string) bool { return bytes.Contains(head, []byte(s)) }
	switch {
	case has("\xEF\xBE\xAD\xDE" + "NullsoftInst"):
		l.Kind = "Installer (NSIS)"
	case has("Inno Setup " + "Setup Data"):
		l.Kind = "Installer (Inno Setup)"
	case p.Section(".wixburn") != nil:
		l.Kind = "Installer (WiX)"
	}
	if wantsAdmin.Match(head) {
		l.find("note", "Asks for administrator rights", "It will be able to change anything on the PC once you allow it.")
	}
	for _, s := range p.Sections {
		name := strings.ToLower(s.Name)
		if strings.HasPrefix(name, "upx") {
			l.find("look", "Packed with UPX", "Its real contents are only visible while it runs. Small tools do this to save space; malware does it to hide.")
			return
		}
		if s.Characteristics&0x20 != 0 && s.Size > 32<<10 {
			if data, err := s.Data(); err == nil && entropy(data) > 7.2 {
				l.find("look", "Its code is packed or encrypted", "Its real contents are only visible while it runs. Copy protection does this as well as malware.")
				return
			}
		}
	}
}

// The manifest every program carries says which rights it asks for.
var wantsAdmin = regexp.MustCompile(`level\s*=\s*["'](requireAdministrator|highestAvailable)["']`)

func entropy(data []byte) float64 {
	var n [256]int
	for _, b := range data {
		n[b]++
	}
	e := 0.0
	for _, c := range n {
		if c > 0 {
			p := float64(c) / float64(len(data))
			e -= p * math.Log2(p)
		}
	}
	return e
}

func (l *Look) names() {
	low := strings.ToLower(l.Name)
	for _, ext := range []string{".pdf.", ".jpg.", ".png.", ".mp4.", ".doc.", ".docx.", ".txt.", ".mp3."} {
		if strings.Contains(low, ext) && l.Kind != "File" {
			l.find("look", "Its name pretends to be another kind of file", "It ends in "+filepath.Ext(low)+", so it runs.")
		}
	}
	if strings.ContainsRune(l.Name, '\u202E') {
		l.find("look", "Its name is written backwards to hide what it is", "")
	}
}

// signature turns what Windows says about the signature into a finding.
func (l *Look) signature(status, signer string) {
	l.Signer = signer
	switch status {
	case "Valid":
		l.Signed = "valid"
		l.Findings = append([]Finding{{"good", "Signed by " + first(signer, "a known company"), "The file is exactly as they released it."}}, l.Findings...)
	case "NotSigned":
		l.Signed = "none"
		l.Findings = append([]Finding{{"look", "Not signed", "Nobody vouches for who made it. Common for small free tools, unusual for a big company's program."}}, l.Findings...)
	case "HashMismatch":
		l.Signed = "broken"
		l.Findings = append([]Finding{{"look", "Changed after it was signed", "Someone altered this file after " + first(signer, "its maker") + " signed it. Don't run it on your PC."}}, l.Findings...)
	case "":
	default:
		l.Signed = "broken"
		l.Findings = append([]Finding{{"look", "Its signature isn't trusted", first(signer, "The signer") + " can't be confirmed by Windows."}}, l.Findings...)
	}
}

/* Second half: what it did while it ran inside Windows Sandbox. This program runs in there too (inside_windows.go)
   and writes these reports to a folder both sides see. */

type FileFact struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
	Kind string `json:"kind"` // new, changed, deleted
}

type Contact struct {
	Host    string `json:"host,omitempty"`
	Address string `json:"address"`
	Port    int    `json:"port"`
	Program string `json:"program"`
}

type Process struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type RegFact struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
}

type Report struct {
	State     string     `json:"state"` // preparing, running, reading, done, failed
	Error     string     `json:"error,omitempty"`
	Started   time.Time  `json:"started"`
	Seconds   int        `json:"seconds"`
	Seen      time.Time  `json:"seen"` // last sign of life
	Files     []FileFact `json:"files"`
	Registry  []RegFact  `json:"registry"`
	Startup   []Change   `json:"startup"` // new ways of starting with Windows, services and tasks
	Contacts  []Contact  `json:"contacts"`
	Processes []Process  `json:"processes"`
	Findings  []Finding  `json:"findings"`
	Cut       int        `json:"cut,omitempty"` // files left out of the list
}

type stat struct {
	size int64
	time int64
}

func compareFiles(a, b map[string]stat) (out []FileFact) {
	for p, now := range b {
		if was, ok := a[p]; !ok {
			out = append(out, FileFact{p, now.size, "new"})
		} else if was != now {
			out = append(out, FileFact{p, now.size, "changed"})
		}
	}
	for p, was := range a {
		if _, ok := b[p]; !ok {
			out = append(out, FileFact{p, was.size, "deleted"})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return
}

func compareValues(a, b map[string]string) (out []RegFact) {
	for p, now := range b {
		if was, ok := a[p]; !ok {
			out = append(out, RegFact{p, "new", "", now})
		} else if was != now {
			out = append(out, RegFact{p, "changed", was, now})
		}
	}
	for p, was := range a {
		if _, ok := b[p]; !ok {
			out = append(out, RegFact{p, "deleted", was, ""})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return
}

// judge puts the things worth knowing first.
func (r *Report) judge() {
	r.Findings = []Finding{}
	add := func(level, title, text string) { r.Findings = append(r.Findings, Finding{level, title, text}) }
	var hosts []string
	for _, c := range r.Contacts {
		if name := first(c.Host, c.Address); !contains(hosts, name) {
			hosts = append(hosts, name)
		}
	}
	for _, c := range r.Startup {
		if c.Kind == "added" {
			add("look", map[string]string{"startup": "Starts with Windows", "services": "Installed a service or driver", "tasks": "Added a scheduled task"}[c.Section], c.Name+": "+first(c.After, c.Detail))
		}
	}
	for _, g := range r.Registry {
		low := strings.ToLower(g.Path)
		switch {
		case strings.Contains(low, `\windows defender`) && g.Kind != "deleted":
			add("look", "Changed Windows Security settings", g.Path)
		case strings.Contains(low, `image file execution options`) || strings.Contains(low, `\winlogon\`):
			add("look", "Changed how Windows starts programs", g.Path)
		}
	}
	programs := 0
	for _, f := range r.Files {
		low := strings.ToLower(f.Path)
		ext := filepath.Ext(low)
		if ext == ".exe" || ext == ".dll" || ext == ".sys" {
			programs++
		}
		if strings.HasSuffix(low, `drivers\etc\hosts`) {
			add("look", "Changed the hosts file", "It decides which server a website's name leads to.")
		}
		if f.Kind != "deleted" && ext == ".sys" {
			add("look", "Placed a driver file", f.Path)
		}
		if f.Kind == "new" && (ext == ".exe" || ext == ".dll") && strings.HasPrefix(low, `c:\windows\`) && !strings.Contains(low, `\installer\`) && !strings.Contains(low, `\temp\`) {
			add("look", "Placed a program inside the Windows folder", f.Path)
		}
	}
	if len(hosts) > 0 {
		add("note", fmt.Sprintf("Went online: %d %s", len(hosts), plural(len(hosts), "server")), strings.Join(hosts[:min(len(hosts), 6)], ", "))
	} else {
		add("good", "Didn't go online", "")
	}
	if n := len(r.Files) + r.Cut; n > 0 {
		add("note", fmt.Sprintf("Touched %d %s", n, plural(n, "file")), fmt.Sprintf("%d of them can run.", programs))
	} else {
		add("good", "Left no files behind", "")
	}
	sort.SliceStable(r.Findings, func(i, j int) bool { return rank(r.Findings[i].Level) < rank(r.Findings[j].Level) })
	if len(r.Findings) > 40 {
		r.Findings = r.Findings[:40]
	}
}

func rank(level string) int { return map[string]int{"look": 0, "note": 1, "good": 2}[level] }

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func plural(n int, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}

// sandboxFile is the settings file Windows Sandbox opens.
func sandboxFile(in, out string, online bool, command string) string {
	esc := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace
	network := "Disable"
	if online {
		network = "Default"
	}
	return `<Configuration>
  <Networking>` + network + `</Networking>
  <VGpu>Disable</VGpu>
  <AudioInput>Disable</AudioInput>
  <VideoInput>Disable</VideoInput>
  <ClipboardRedirection>Disable</ClipboardRedirection>
  <PrinterRedirection>Disable</PrinterRedirection>
  <ProtectedClient>Enable</ProtectedClient>
  <MappedFolders>
    <MappedFolder><HostFolder>` + esc(in) + `</HostFolder><SandboxFolder>C:\Grim\in</SandboxFolder><ReadOnly>true</ReadOnly></MappedFolder>
    <MappedFolder><HostFolder>` + esc(out) + `</HostFolder><SandboxFolder>C:\Grim\out</SandboxFolder><ReadOnly>false</ReadOnly></MappedFolder>
  </MappedFolders>
  <LogonCommand><Command>` + esc(command) + `</Command></LogonCommand>
</Configuration>
`
}
