package main

import (
	"fmt"
	"sync"
	"time"
)

/* Sound guard: the devices that were chosen stay chosen. The rules are plain data here; the Windows part is in
   sound_windows.go. */

const (
	playback = 0
	recorder = 1
)

type Device struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Flow  int    `json:"flow"`
	Ready bool   `json:"ready"` // plugged in and turned on
}

type Wanted struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (w Wanted) set() bool { return w.ID != "" }

type Rule struct {
	App    string `json:"app"` // discord.exe
	Output Wanted `json:"output"`
	Input  Wanted `json:"input"`
}

type SoundConfig struct {
	On         bool   `json:"on"`
	Tell       bool   `json:"tell"` // a Windows notification when something was put back
	Output     Wanted `json:"output"`
	Calls      Wanted `json:"calls"` // the "communications" device
	Input      Wanted `json:"input"`
	InputCalls Wanted `json:"inputCalls"`
	Rules      []Rule `json:"rules"`
}

// Sounds is what the guard needs from Windows.
type Sounds interface {
	Devices() ([]Device, error)
	Default(flow int, calls bool) (string, error)
	SetDefault(id string, calls bool) error
	Apps() []Running
	AppDevice(pid uint32, flow int) (string, error)
	SetAppDevice(pid uint32, flow int, id string) error
}

type Running struct {
	Name    string `json:"name"`
	PID     uint32 `json:"pid"`
	Playing bool   `json:"playing"` // it has sound open now
}

type Event struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"`
	Good bool      `json:"good"`
}

// find matches by ID, or by name when Windows gave the same device a new ID (another USB port, a new driver).
func find(devices []Device, flow int, w Wanted) *Device {
	var named []*Device
	for i := range devices {
		d := &devices[i]
		if d.Flow != flow || !d.Ready {
			continue
		}
		if d.ID == w.ID {
			return d
		}
		if d.Name == w.Name {
			named = append(named, d)
		}
	}
	if len(named) == 1 {
		return named[0]
	}
	return nil
}

func nameOf(devices []Device, id string) string {
	for _, d := range devices {
		if d.ID == id {
			return d.Name
		}
	}
	return "another device"
}

type Guard struct {
	mu      sync.Mutex
	events  []Event
	fixes   map[string][]time.Time // what -> when it was put back lately
	resting map[string]time.Time
	refused map[string]bool
	tell    func(string)
	save    func([]Event)
}

const (
	manyFixes = 5
	fixWindow = 2 * time.Minute
	restFor   = 15 * time.Minute
)

func (g *Guard) add(now time.Time, good bool, text string) {
	g.events = append(g.events, Event{now, text, good})
	if len(g.events) > 200 {
		g.events = g.events[len(g.events)-200:]
	}
	if g.save != nil {
		g.save(g.events)
	}
	if g.tell != nil {
		g.tell(text)
	}
}

// may says if a fix can go ahead. When another program keeps changing it back, the guard steps aside for a while.
func (g *Guard) may(what string, now time.Time) bool {
	if until, ok := g.resting[what]; ok {
		if now.Before(until) {
			return false
		}
		delete(g.resting, what)
	}
	var recent []time.Time
	for _, t := range g.fixes[what] {
		if now.Sub(t) < fixWindow {
			recent = append(recent, t)
		}
	}
	if len(recent) >= manyFixes {
		g.resting[what] = now.Add(restFor)
		delete(g.fixes, what)
		g.add(now, false, "Another program keeps changing "+what+". The guard leaves it alone for 15 minutes.")
		return false
	}
	g.fixes[what] = append(recent, now)
	return true
}

// once says one time that Windows refuses something, instead of every few seconds.
func (g *Guard) once(what string, now time.Time, err error) {
	if !g.refused[what] {
		g.refused[what] = true
		g.add(now, false, fmt.Sprintf("Windows doesn't let %s be chosen (%v).", what, err))
	}
}

func newGuard() *Guard {
	return &Guard{fixes: map[string][]time.Time{}, resting: map[string]time.Time{}, refused: map[string]bool{}}
}

// check compares what Windows uses with what was chosen, and puts it back. Returns how many things it changed.
func (g *Guard) check(s Sounds, c SoundConfig, now time.Time) (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !c.On {
		return 0, nil
	}
	devices, err := s.Devices()
	if err != nil {
		return 0, err
	}
	changed := 0
	for _, d := range []struct {
		what  string
		want  Wanted
		flow  int
		calls bool
	}{{"the main output", c.Output, playback, false}, {"the output for calls", c.Calls, playback, true},
		{"the main microphone", c.Input, recorder, false}, {"the microphone for calls", c.InputCalls, recorder, true}} {
		want := find(devices, d.flow, d.want)
		if !d.want.set() || want == nil {
			continue // not chosen, or not plugged in now
		}
		have, err := s.Default(d.flow, d.calls)
		if err != nil || have == want.ID || !g.may(d.what, now) {
			continue
		}
		if err := s.SetDefault(want.ID, d.calls); err != nil {
			g.add(now, false, fmt.Sprintf("Couldn't put %s back to %s.", d.what, want.Name))
			continue
		}
		changed++
		g.add(now, true, fmt.Sprintf("%s was %s. Back to %s.", capital(d.what), nameOf(devices, have), want.Name))
	}
	if len(c.Rules) == 0 {
		return changed, nil
	}
	apps := s.Apps()
	for _, r := range c.Rules {
		for flow, w := range []Wanted{r.Output, r.Input} {
			want := find(devices, flow, w)
			if !w.set() || want == nil {
				continue
			}
			what := r.App + "'s " + []string{"output", "microphone"}[flow]
			fixed := ""
			for _, a := range apps {
				if !same(a.Name, r.App) {
					continue
				}
				have, err := s.AppDevice(a.PID, flow)
				if err != nil {
					if a.Playing { // Windows only knows apps that have made a sound; the others wait for theirs
						g.once(what, now, err)
					}
					continue
				}
				if have == want.ID {
					continue
				}
				if fixed == "" && !g.may(what, now) {
					break
				}
				if err := s.SetAppDevice(a.PID, flow, want.ID); err != nil {
					g.once(what, now, err)
				} else {
					fixed = first(have, "default")
				}
			}
			if fixed != "" {
				changed++
				was := "the default device"
				if fixed != "default" {
					was = nameOf(devices, fixed)
				}
				g.add(now, true, fmt.Sprintf("%s was %s. Now %s.", capital(what), was, want.Name))
			}
		}
	}
	return changed, nil
}

func (g *Guard) list() []Event {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]Event{}, g.events...)
}
