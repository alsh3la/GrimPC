package main

import (
	"testing"
	"time"
)

type fakeSounds struct {
	devices []Device
	def     map[[2]any]string
	apps    []Running
	app     map[uint32]string
}

func (f *fakeSounds) Devices() ([]Device, error) { return f.devices, nil }
func (f *fakeSounds) Default(flow int, calls bool) (string, error) {
	return f.def[[2]any{flow, calls}], nil
}
func (f *fakeSounds) SetDefault(id string, calls bool) error {
	for _, d := range f.devices {
		if d.ID == id {
			f.def[[2]any{d.Flow, calls}] = id
		}
	}
	return nil
}
func (f *fakeSounds) Apps() []Running { return f.apps }
func (f *fakeSounds) AppDevice(pid uint32, flow int) (string, error) {
	return f.app[pid*2+uint32(flow)], nil
}
func (f *fakeSounds) SetAppDevice(pid uint32, flow int, id string) error {
	f.app[pid*2+uint32(flow)] = id
	return nil
}

func astro() *fakeSounds {
	return &fakeSounds{
		devices: []Device{{"g", "Astro Game", 0, true}, {"v", "Astro Voice", 0, true}, {"m", "Astro Mic", 1, true}, {"tv", "TV", 0, false}},
		def:     map[[2]any]string{{0, false}: "v", {0, true}: "v", {1, false}: "m", {1, true}: "m"},
		apps:    []Running{{"Discord.exe", 7, true}, {"Discord.exe", 8, false}, {"game.exe", 9, true}},
		app:     map[uint32]string{},
	}
}

func TestGuard(t *testing.T) {
	f, g, now := astro(), newGuard(), time.Now()
	c := SoundConfig{On: true, Output: Wanted{"g", "Astro Game"}, Calls: Wanted{"v", "Astro Voice"}, Rules: []Rule{{App: "discord.exe", Output: Wanted{"v", "Astro Voice"}}}}
	if n, err := g.check(f, c, now); n != 2 || err != nil {
		t.Fatal(n, err, g.events)
	}
	if f.def[[2]any{0, false}] != "g" || f.app[14] != "v" || f.app[16] != "v" || f.app[18] != "" {
		t.Fatal(f.def, f.app)
	}
	if n, _ := g.check(f, c, now); n != 0 {
		t.Fatal("changed again")
	}
	// Unplugged: nothing to put back to.
	c.Output = Wanted{"tv", "TV"}
	if n, _ := g.check(f, c, now); n != 0 {
		t.Fatal("chose an unplugged device")
	}
	// The same device with a new ID.
	f.devices[0].ID = "g2"
	f.def[[2]any{0, false}] = "v"
	c.Output = Wanted{"g", "Astro Game"}
	if g.check(f, c, now); f.def[[2]any{0, false}] != "g2" {
		t.Fatal(f.def)
	}
	if c.On = false; true {
		f.def[[2]any{0, false}] = "v"
		if n, _ := g.check(f, c, now); n != 0 {
			t.Fatal("off is off")
		}
	}
}

func TestGuardStepsAside(t *testing.T) {
	f, g, now := astro(), newGuard(), time.Now()
	c := SoundConfig{On: true, Output: Wanted{"g", "Astro Game"}}
	n := 0
	for i := 0; i < 20; i++ {
		f.def[[2]any{0, false}] = "v" // something keeps changing it
		k, _ := g.check(f, c, now.Add(time.Duration(i)*3*time.Second))
		n += k
	}
	if n != manyFixes || g.events[len(g.events)-1].Good {
		t.Fatal(n, g.events)
	}
	if k, _ := g.check(f, c, now.Add(20*time.Minute)); k != 1 {
		t.Fatal("never came back")
	}
}
