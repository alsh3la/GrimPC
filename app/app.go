package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

type Config struct {
	Sound   SoundConfig            `json:"sound"`
	Screens map[string]ScreenSetup `json:"screens"`
	Asked   bool                   `json:"asked"` // whether to keep running was answered
}

type App struct {
	data   string
	ctx    context.Context
	stop   context.CancelFunc
	snaps  Snapshots
	guard  *Guard
	update *Updater
	screen *Session
	quit   func()

	mu     sync.Mutex
	config Config

	snapping sync.Mutex // one snapshot at a time
	busy     bool       // under mu
	counts   map[string]int
	runs     sync.Mutex // one program in the sandbox at a time
}

func newApp(data string) *App {
	a := &App{data: data, snaps: Snapshots{filepath.Join(data, "snapshots")}, guard: newGuard(), counts: map[string]int{}, quit: func() {}}
	a.ctx, a.stop = context.WithCancel(context.Background())
	a.config = Config{Sound: SoundConfig{Tell: true}}
	readJSON(filepath.Join(data, "config.json"), &a.config)
	if a.config.Screens == nil {
		a.config.Screens = map[string]ScreenSetup{}
	}
	readJSON(filepath.Join(data, "counts.json"), &a.counts)
	readJSON(filepath.Join(data, "events.json"), &a.guard.events)
	a.guard.save = func(list []Event) { writeJSON(filepath.Join(data, "events.json"), list) }
	a.screen = newSession(a)
	exe, _ := os.Executable()
	a.update = &Updater{app: a, source: latestRelease, exe: exe}
	return a
}

func readJSON(p string, v any) bool {
	raw, err := os.ReadFile(p)
	return err == nil && json.Unmarshal(raw, v) == nil
}

func writeJSON(p string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	os.MkdirAll(filepath.Dir(p), 0o700)
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func (a *App) settings() Config {
	a.mu.Lock()
	defer a.mu.Unlock()
	c := a.config
	c.Screens = map[string]ScreenSetup{}
	for k, v := range a.config.Screens {
		c.Screens[k] = v
	}
	return c
}

func (a *App) change(f func(*Config)) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	f(&a.config)
	return writeJSON(filepath.Join(a.data, "config.json"), a.config)
}

/* What goes on in the background. */

const guardEvery = 3 * time.Second

func (a *App) background() {
	go func() {
		// Windows starts a lot at once; the first snapshot can wait until that is over.
		wait := 2 * time.Minute
		if len(a.snaps.ids()) == 0 {
			wait = 0
		}
		for {
			select {
			case <-a.ctx.Done():
				return
			case <-time.After(wait):
			}
			if ids := a.snaps.ids(); len(ids) == 0 {
				a.snapshot("first")
			} else if time.Since(when(ids[len(ids)-1])) > 20*time.Hour {
				a.snapshot("daily")
			}
			wait = 30 * time.Minute
		}
	}()
	go func() {
		for {
			c := a.settings()
			if c.Sound.On {
				if err := soundSession(func(s Sounds) error {
					_, err := a.guard.check(s, c.Sound, time.Now())
					return err
				}); err != nil {
					log.Print("sound: ", err)
				}
			}
			a.keepRamps(c)
			select {
			case <-a.ctx.Done():
				return
			case <-time.After(guardEvery):
			}
		}
	}()
}

// keepRamps puts the screen correction back after a game, a driver or sleep took it off.
func (a *App) keepRamps(c Config) {
	if a.screen.holds() {
		return // measuring or trying something
	}
	for id, s := range c.Screens {
		if s.On {
			want := s.ramp()
			if have, err := getRamp(id); err == nil && !close2(have, want) {
				setRamp(id, want)
			}
		}
	}
}

func (a *App) snapshot(why string) (*Snapshot, error) {
	a.snapping.Lock()
	defer a.snapping.Unlock()
	set := func(on bool) { a.mu.Lock(); a.busy = on; a.mu.Unlock() }
	set(true)
	defer set(false)
	x := collect(why)
	for name, err := range x.Failed {
		log.Print("snapshot: ", name, ": ", err)
	}
	ids := a.snaps.ids()
	if err := a.snaps.save(x); err != nil {
		return nil, err
	}
	n := 0
	if len(ids) > 0 {
		if last, err := a.snaps.load(ids[len(ids)-1]); err == nil {
			n = len(compare(last, x))
		}
	}
	a.snaps.tidy(time.Now())
	a.mu.Lock()
	a.counts[x.ID] = n
	left := a.snaps.ids()
	for id := range a.counts {
		if !slices.Contains(left, id) {
			delete(a.counts, id)
		}
	}
	writeJSON(filepath.Join(a.data, "counts.json"), a.counts)
	a.mu.Unlock()
	return x, nil
}

func (a *App) close() {
	a.stop()
	a.screen.end()
	for id, s := range a.settings().Screens {
		if s.On {
			setRamp(id, plainRamp())
		}
	}
}

/* What the window asks for. */

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, text string, err error) {
	if err != nil {
		log.Print(text, " ", err)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": text})
}

func read(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(v); err != nil {
		fail(w, http.StatusBadRequest, "That request wasn't understood.", err)
		return false
	}
	return true
}

type day struct {
	ID      string    `json:"id"`
	At      time.Time `json:"at"`
	Changes int       `json:"changes"`
}

func (a *App) days() []day {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []day{}
	for _, id := range a.snaps.ids() {
		out = append(out, day{id, when(id), a.counts[id]})
	}
	return out
}

func (a *App) routes() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		c := a.settings()
		a.mu.Lock()
		busy := a.busy
		a.mu.Unlock()
		reply(w, map[string]any{"version": version, "snapshots": a.days(), "busy": busy, "background": autostartOn(), "asked": c.Asked,
			"sound": c.Sound, "events": a.guard.list(), "screens": c.Screens, "looks": a.looks()})
	})
	m.HandleFunc("POST /api/background", func(w http.ResponseWriter, r *http.Request) {
		var v struct{ On bool }
		if !read(w, r, &v) {
			return
		}
		if err := setAutostart(v.On); err != nil {
			fail(w, 500, "Windows didn't save that.", err)
			return
		}
		a.change(func(c *Config) { c.Asked = true })
		reply(w, true)
	})
	m.HandleFunc("POST /api/snapshot", func(w http.ResponseWriter, r *http.Request) {
		x, err := a.snapshot("asked")
		if err != nil {
			fail(w, 500, "The snapshot couldn't be saved.", err)
			return
		}
		reply(w, map[string]any{"id": x.ID, "failed": x.Failed})
	})
	m.HandleFunc("GET /api/changes", a.changes)
	m.HandleFunc("POST /api/undo", a.undo)
	m.HandleFunc("GET /api/sound", func(w http.ResponseWriter, r *http.Request) {
		out := map[string]any{"config": a.settings().Sound, "events": a.guard.list()}
		err := soundSession(func(s Sounds) error {
			devices, err := s.Devices()
			if err != nil {
				return err
			}
			now := map[string]string{}
			for key, d := range map[string]struct {
				flow  int
				calls bool
			}{"output": {playback, false}, "calls": {playback, true}, "input": {recorder, false}, "inputCalls": {recorder, true}} {
				now[key], _ = s.Default(d.flow, d.calls)
			}
			out["devices"], out["now"] = devices, now
			seen, apps := map[string]bool{}, []Running{}
			all := s.Apps()
			slices.SortStableFunc(all, func(x, y Running) int {
				if x.Playing != y.Playing {
					if x.Playing {
						return -1
					}
					return 1
				}
				return strings.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name))
			})
			for _, p := range all {
				if low := strings.ToLower(p.Name); !seen[low] {
					seen[low] = true
					apps = append(apps, p)
				}
			}
			out["apps"] = apps
			return nil
		})
		if err != nil {
			out["error"] = err.Error()
		}
		reply(w, out)
	})
	m.HandleFunc("POST /api/sound", func(w http.ResponseWriter, r *http.Request) {
		var v SoundConfig
		if !read(w, r, &v) {
			return
		}
		before := a.settings().Sound
		if err := a.change(func(c *Config) { c.Sound = v }); err != nil {
			fail(w, 500, "That couldn't be saved.", err)
			return
		}
		// An app that lost its rule gets the default device again, instead of keeping ours for ever.
		var freed []Rule
		for _, old := range before.Rules {
			for _, one := range v.Rules {
				if same(one.App, old.App) {
					if one.Output.set() {
						old.Output = Wanted{}
					}
					if one.Input.set() {
						old.Input = Wanted{}
					}
				}
			}
			if old.Output.set() || old.Input.set() {
				freed = append(freed, old)
			}
		}
		err := soundSession(func(s Sounds) error {
			for _, p := range s.Apps() {
				for _, old := range freed {
					if same(p.Name, old.App) {
						for flow, was := range []Wanted{old.Output, old.Input} {
							if was.set() {
								s.SetAppDevice(p.PID, flow, "")
							}
						}
					}
				}
			}
			_, err := a.guard.check(s, v, time.Now())
			return err
		})
		if err != nil {
			fail(w, 500, "Saved, but Windows didn't let it be used: "+err.Error(), err)
			return
		}
		reply(w, true)
	})
	a.xrayRoutes(m)
	a.screen.routes(m)
	m.HandleFunc("GET /api/update", a.update.status)
	m.HandleFunc("POST /api/update", a.update.start)
	m.HandleFunc("POST /api/restart", a.update.restart)
	return m
}

func (a *App) changes(w http.ResponseWriter, r *http.Request) {
	from, err1 := a.snaps.load(r.URL.Query().Get("from"))
	to, err2 := a.snaps.load(r.URL.Query().Get("to"))
	if err := errors.Join(err1, err2); err != nil {
		fail(w, http.StatusNotFound, "That snapshot isn't there anymore.", err)
		return
	}
	missing := []string{}
	for _, s := range sections {
		if from.Failed[s] != "" || to.Failed[s] != "" {
			missing = append(missing, s)
		}
	}
	reply(w, map[string]any{"changes": compare(from, to), "missing": missing})
}

/* Putting a change back. What needs an administrator is done by this same program started again with that right. */

type adminJob struct {
	Do     string `json:"do"` // undo or sandbox
	Change Change `json:"change"`
	Was    *Item  `json:"was,omitempty"`
}

func (a *App) undo(w http.ResponseWriter, r *http.Request) {
	var v struct{ From, To, ID string }
	if !read(w, r, &v) {
		return
	}
	from, err1 := a.snaps.load(v.From)
	to, err2 := a.snaps.load(v.To)
	if err := errors.Join(err1, err2); err != nil {
		fail(w, http.StatusNotFound, "That snapshot isn't there anymore.", err)
		return
	}
	i := slices.IndexFunc(compare(from, to), func(c Change) bool { return c.ID == v.ID })
	if i < 0 {
		fail(w, http.StatusNotFound, "That change isn't there anymore.", nil)
		return
	}
	c := compare(from, to)[i]
	if c.Undo == "" {
		fail(w, http.StatusBadRequest, errOdd.Error(), nil)
		return
	}
	if now, there := sectionNow(c.Section)[c.Key]; there != (c.Kind != "removed") || (there && now.Value != c.After) {
		fail(w, http.StatusConflict, "It has changed again since then. Take a new snapshot to see how it is now.", nil)
		return
	}
	job := adminJob{Do: "undo", Change: c}
	if was, ok := from.Sections[c.Section][c.Key]; ok {
		job.Was = &was
	}
	var err error
	if c.Admin && !isAdmin() {
		err = elevate(job)
	} else {
		err = putBack(c, job.Was)
	}
	if err != nil {
		fail(w, 500, err.Error(), err)
		return
	}
	reply(w, true)
}

func jobText(j adminJob) string {
	raw, _ := json.Marshal(j)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func readJob(s string) (j adminJob, err error) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err == nil {
		err = json.Unmarshal(raw, &j)
	}
	return
}

/* Program X-ray. Each program has a folder: in (it, and this program), out (the report) and look.json. */

type Visit struct {
	ID     string    `json:"id"`
	At     time.Time `json:"at"`
	Look   *Look     `json:"look"`
	Report *Report   `json:"report,omitempty"`
}

var visitID = regexp.MustCompile(`^\d{8}-\d{6}$`)

func (a *App) xrayFolder(id string) string { return filepath.Join(a.data, "xray", id) }

func (a *App) visit(id string) (*Visit, bool) {
	if !visitID.MatchString(id) {
		return nil, false
	}
	v := &Visit{ID: id, At: when(id), Look: &Look{}}
	if !readJSON(filepath.Join(a.xrayFolder(id), "look.json"), v.Look) {
		return nil, false
	}
	r := &Report{}
	if readJSON(filepath.Join(a.xrayFolder(id), "out", "report.json"), r) {
		if r.State != "done" && r.State != "failed" && time.Since(r.Seen) > 5*time.Minute {
			r.State, r.Error = "failed", "The sandbox was closed before the report was ready."
		}
		v.Report = r
	}
	return v, true
}

func (a *App) looks() []map[string]any {
	out := []map[string]any{}
	list, _ := os.ReadDir(filepath.Join(a.data, "xray"))
	for i := len(list) - 1; i >= 0 && len(out) < 30; i-- {
		if v, ok := a.visit(list[i].Name()); ok {
			state := ""
			if v.Report != nil {
				state = v.Report.State
			}
			out = append(out, map[string]any{"id": v.ID, "at": v.At, "name": v.Look.Name, "signed": v.Look.Signed, "signer": v.Look.Signer, "state": state})
		}
	}
	return out
}

func (a *App) lookAt(path string) (string, error) {
	l, err := examine(path)
	if err != nil {
		return "", err
	}
	askSigner(l)
	id := time.Now().Format(stamp)
	return id, writeJSON(filepath.Join(a.xrayFolder(id), "look.json"), l)
}

func copyFile(to, from string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o700)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

func (a *App) xrayRoutes(m *http.ServeMux) {
	answer := func(w http.ResponseWriter, path string) {
		id, err := a.lookAt(path)
		if err != nil {
			fail(w, 500, "That file couldn't be read.", err)
			return
		}
		v, _ := a.visit(id)
		reply(w, v)
	}
	m.HandleFunc("POST /api/xray/pick", func(w http.ResponseWriter, r *http.Request) {
		path, err := pickFile(r.Context())
		if err != nil {
			fail(w, 500, "The file window couldn't be opened.", err)
			return
		}
		if path == "" {
			reply(w, nil)
			return
		}
		answer(w, path)
	})
	// A dropped file: the browser gives its contents, not where it is.
	m.HandleFunc("POST /api/xray/drop", func(w http.ResponseWriter, r *http.Request) {
		name, _ := url.QueryUnescape(r.URL.Query().Get("name"))
		name = filepath.Base(strings.ReplaceAll(name, `\`, "/"))
		if name == "." || name == "/" || strings.ContainsAny(name, `<>:"|?*`) {
			name = "program.exe"
		}
		dir := filepath.Join(a.data, "dropped", time.Now().Format(stamp))
		os.MkdirAll(dir, 0o700)
		p := filepath.Join(dir, name)
		f, err := os.Create(p)
		if err == nil {
			_, err = io.Copy(f, http.MaxBytesReader(w, r.Body, 8<<30))
			err = errors.Join(err, f.Close())
		}
		if err != nil {
			os.RemoveAll(dir)
			fail(w, 500, "The file couldn't be saved. Is the disk full?", err)
			return
		}
		answer(w, p)
	})
	m.HandleFunc("GET /api/xray/sandbox", func(w http.ResponseWriter, r *http.Request) {
		edition, can := windowsEdition()
		reply(w, map[string]any{"ready": sandboxReady(), "edition": edition, "can": can})
	})
	m.HandleFunc("POST /api/xray/sandbox", func(w http.ResponseWriter, r *http.Request) {
		if err := elevate(adminJob{Do: "sandbox"}); err != nil {
			fail(w, 500, err.Error(), err)
			return
		}
		reply(w, true)
	})
	m.HandleFunc("GET /api/xray/{id}", func(w http.ResponseWriter, r *http.Request) {
		if v, ok := a.visit(r.PathValue("id")); ok {
			reply(w, v)
		} else {
			fail(w, 404, "That report isn't there anymore.", nil)
		}
	})
	m.HandleFunc("DELETE /api/xray/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		v, ok := a.visit(id)
		if !ok {
			fail(w, 404, "That report isn't there anymore.", nil)
			return
		}
		if rel, err := filepath.Rel(filepath.Join(a.data, "dropped"), v.Look.Path); err == nil && !strings.HasPrefix(rel, "..") {
			os.RemoveAll(filepath.Dir(v.Look.Path)) // our own copy of a dropped file
		}
		if err := os.RemoveAll(a.xrayFolder(id)); err != nil {
			fail(w, 500, "It couldn't be removed. Close Windows Sandbox first.", err)
			return
		}
		reply(w, true)
	})
	m.HandleFunc("POST /api/xray/{id}/run", func(w http.ResponseWriter, r *http.Request) {
		var o struct{ Online bool }
		if !read(w, r, &o) {
			return
		}
		a.runs.Lock()
		defer a.runs.Unlock()
		v, ok := a.visit(r.PathValue("id"))
		if !ok {
			fail(w, 404, "That report isn't there anymore.", nil)
			return
		}
		if !sandboxReady() {
			fail(w, http.StatusConflict, "Windows Sandbox isn't turned on.", nil)
			return
		}
		dir := a.xrayFolder(v.ID)
		in, out := filepath.Join(dir, "in"), filepath.Join(dir, "out")
		os.RemoveAll(in)
		os.RemoveAll(out)
		err := errors.Join(os.MkdirAll(in, 0o700), os.MkdirAll(out, 0o700))
		if err == nil {
			err = copyFile(filepath.Join(in, v.Look.Name), v.Look.Path)
		}
		if err != nil {
			fail(w, 500, "The program couldn't be read. Was it moved or deleted?", err)
			return
		}
		// The agent sits in a folder of its own, so it can never have the program's name.
		os.MkdirAll(filepath.Join(in, "grim"), 0o700)
		if err := copyFile(filepath.Join(in, "grim", "GrimPC.exe"), a.update.exe); err != nil {
			fail(w, 500, "The sandbox couldn't be prepared.", err)
			return
		}
		now := time.Now()
		writeJSON(filepath.Join(out, "report.json"), Report{State: "preparing", Started: now, Seen: now})
		command := `C:\Grim\in\grim\GrimPC.exe --inside C:\Grim\out "C:\Grim\in\` + v.Look.Name + `"`
		file := filepath.Join(dir, "Grim.wsb")
		if err = os.WriteFile(file, []byte(sandboxFile(in, out, o.Online, command)), 0o600); err == nil {
			err = openSandbox(file)
		}
		if err != nil {
			fail(w, 500, "Windows Sandbox didn't open.", err)
			return
		}
		reply(w, true)
	})
	m.HandleFunc("POST /api/xray/{id}/stop", func(w http.ResponseWriter, r *http.Request) {
		if v, ok := a.visit(r.PathValue("id")); ok {
			os.WriteFile(filepath.Join(a.xrayFolder(v.ID), "out", "stop.txt"), []byte("stop"), 0o600)
		}
		reply(w, true)
	})
}
