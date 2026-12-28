package main

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"testing"
)

func TestLookAtScript(t *testing.T) {
	p := filepath.Join(t.TempDir(), "photo.jpg.bat")
	os.WriteFile(p, []byte("echo hi"), 0o600)
	l, err := examine(p)
	if err != nil || l.Kind != "Script" || len(l.Findings) != 1 || l.Findings[0].Level != "look" {
		t.Fatal(l, err)
	}
	l.signature("NotSigned", "")
	if l.Findings[0].Title != "Not signed" {
		t.Fatal(l.Findings)
	}
}

func TestReport(t *testing.T) {
	r := Report{
		Files:    compareFiles(map[string]stat{`C:\a`: {1, 1}, `C:\b`: {1, 1}}, map[string]stat{`C:\a`: {2, 1}, `C:\Windows\System32\drivers\x.sys`: {9, 1}}),
		Registry: compareValues(map[string]string{"k": "1"}, map[string]string{"k": "2", "n": "3"}),
		Contacts: []Contact{{Host: "a.example", Address: "1.1.1.1", Port: 443}, {Host: "a.example", Address: "1.1.1.2", Port: 443}},
		Startup:  []Change{{Section: "startup", Kind: "added", Name: "x", After: "x.exe"}},
	}
	if len(r.Files) != 3 || len(r.Registry) != 2 {
		t.Fatal(r)
	}
	r.judge()
	if r.Findings[0].Title != "Starts with Windows" || r.Findings[1].Title != "Placed a driver file" || r.Findings[2].Title != "Went online: 1 server" {
		t.Fatal(r.Findings)
	}
}

func TestSandboxFile(t *testing.T) {
	var x struct {
		Networking   string
		LogonCommand struct{ Command string }
	}
	if err := xml.Unmarshal([]byte(sandboxFile(`C:\A & B`, `C:\out`, false, `"C:\x.exe" --inside`)), &x); err != nil || x.Networking != "Disable" || x.LogonCommand.Command != `"C:\x.exe" --inside` {
		t.Fatal(err, x)
	}
}
