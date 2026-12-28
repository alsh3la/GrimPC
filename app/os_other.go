//go:build !windows

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

/* A pretend PC, to work on the window and run the tests away from Windows. */

var pretendSound = func() *pretend {
	return &pretend{def: map[[2]any]string{{0, false}: "v", {0, true}: "v", {1, false}: "m", {1, true}: "m"}, app: map[uint32]string{}}
}()

type pretend struct {
	def map[[2]any]string
	app map[uint32]string
}

var pretendDevices = []Device{{"g", "Headphones (Astro A50 Game)", 0, true}, {"v", "Headset Earphone (Astro A50 Voice)", 0, true}, {"mon", "Monitor (NVIDIA High Definition Audio)", 0, true},
	{"spk", "Speakers (Realtek(R) Audio)", 0, false}, {"m", "Headset Microphone (Astro A50 Voice)", 1, true}}

func (p *pretend) Devices() ([]Device, error) { return pretendDevices, nil }
func (p *pretend) Default(flow int, calls bool) (string, error) {
	return p.def[[2]any{flow, calls}], nil
}
func (p *pretend) SetDefault(id string, calls bool) error {
	for _, d := range pretendDevices {
		if d.ID == id {
			p.def[[2]any{d.Flow, calls}] = id
		}
	}
	return nil
}
func (p *pretend) Apps() []Running {
	return []Running{{"Discord.exe", 7, true}, {"cod.exe", 9, true}, {"msedge.exe", 11, false}, {"explorer.exe", 12, false}, {"Spotify.exe", 13, false}}
}
func (p *pretend) AppDevice(pid uint32, flow int) (string, error) {
	return p.app[pid*2+uint32(flow)], nil
}
func (p *pretend) SetAppDevice(pid uint32, flow int, id string) error {
	p.app[pid*2+uint32(flow)] = id
	return nil
}
func soundSession(f func(Sounds) error) error { return f(pretendSound) }

func collect(why string) *Snapshot {
	time.Sleep(300 * time.Millisecond)
	x := &Snapshot{}
	if !readJSON(filepath.Join(dataFolder(), "pretend.json"), x) {
		x.Sections = map[string]map[string]Item{"power": {"sleep": {Name: "Sleep after", Value: "30 min", Raw: "1800"}}}
	}
	x.At, x.Why = time.Now(), why
	return x
}
func sectionNow(name string) facts             { return collect("").Sections[name] }
func putBack(Change, *Item) error              { return nil }
func elevate(adminJob) error                   { return errors.New("Windows asked for permission and it wasn't given.") }
func adminWork(adminJob) error                 { return nil }
func isAdmin() bool                            { return false }
func inside(string, string)                    {}
func sandboxReady() bool                       { return exists(filepath.Join(dataFolder(), "sandbox")) }
func windowsEdition() (string, bool)           { return "Professional", true }
func openSandbox(string) error                 { return nil }
func pickFile(context.Context) (string, error) { return os.Getenv("GRIM_PICK"), nil }
func askSigner(l *Look) {
	l.Product, l.Version, l.From = "Example tool", "1.2", "https://example.com/download"
	l.signature("NotSigned", "")
}

type Screen struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

var pretendRamp = plainRamp()

func screenList() []Screen           { return []Screen{{`\\.\DISPLAY1`, "Generic PnP Monitor"}} }
func setRamp(_ string, r Ramp) error { pretendRamp = r; return nil }
func getRamp(string) (Ramp, error)   { return pretendRamp, nil }
func autostartOn() bool              { return exists(filepath.Join(dataFolder(), "autostart")) }
func setAutostart(on bool) error {
	p := filepath.Join(dataFolder(), "autostart")
	if !on {
		return os.Remove(p)
	}
	return os.WriteFile(p, nil, 0o600)
}
func dataFolder() string {
	return first(os.Getenv("GRIM_HOME"), filepath.Join(os.TempDir(), "grimpc"))
}
func message(text string)         { println(strings.TrimSpace(text)) }
func startTray(*App, func())      {}
func removeTray()                 {}
func dressWindows(string, string) {}
func diskFull(err error) bool     { return errors.Is(err, syscall.ENOSPC) }

var errOdd = errors.New("This can't be put back from here.")
