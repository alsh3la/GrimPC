package main

import (
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

/* Measuring together with the phone. A small server is open to the home network only while the calibration page is,
   and only for someone who has the code from the screen. */

//go:embed phone.html
var phonePage []byte

type Session struct {
	app *App

	mu       sync.Mutex
	server   *http.Server
	url      string
	token    string
	screen   string
	seen     time.Time // the window asked for news
	joined   string    // the phone's name
	index    int       // the patch to show; -1 before the phone starts
	shown    int       // the patch the window says is on screen
	shownAt  time.Time
	readings []Reading
	failure  string
	done     bool
	trying   time.Time // a correction is being tried until then
	tried    string
}

func newSession(a *App) *Session { return &Session{app: a, index: -1, shown: -1} }

// holds: the background leaves the screens alone for now.
func (s *Session) holds() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.server != nil && time.Since(s.seen) > 20*time.Second { // the window was closed in the middle
		s.stop()
	}
	return s.server != nil || time.Now().Before(s.trying)
}

func (s *Session) stop() {
	if s.server != nil {
		s.server.Close()
		s.server, s.url, s.token = nil, "", ""
	}
}

func (s *Session) end() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stop()
}

// homeAddress is this PC's address on the network it reaches others through. Nothing is sent for that.
func homeAddress() (string, error) {
	c, err := net.Dial("udp", "192.0.2.1:9")
	if err != nil {
		return "", err
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).IP.String(), nil
}

func (s *Session) restart() {
	s.index, s.shown, s.readings, s.failure, s.done = -1, -1, nil, "", false
}

func (s *Session) begin(screen string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stop()
	s.restart()
	s.joined, s.screen, s.seen = "", screen, time.Now()
	ip, err := homeAddress()
	if err != nil {
		return err
	}
	l, err := net.Listen("tcp", net.JoinHostPort(ip, "0"))
	if err != nil {
		return err
	}
	raw := make([]byte, 12)
	rand.Read(raw)
	s.token = hex.EncodeToString(raw)
	s.url = fmt.Sprintf("http://%s/s/%s/", l.Addr(), s.token)
	s.server = &http.Server{Handler: s.phone("/s/" + s.token + "/"), ReadTimeout: 10 * time.Second, WriteTimeout: 20 * time.Second}
	go s.server.Serve(l)
	return nil
}

// settle is how long a patch is on screen before it counts: slow panels need a moment.
const settle = 350 * time.Millisecond

func (s *Session) phone(base string) http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET "+base+"{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(phonePage)
	})
	m.HandleFunc("POST "+base+"join", func(w http.ResponseWriter, r *http.Request) {
		var v struct{ Name string }
		if !read(w, r, &v) {
			return
		}
		s.mu.Lock()
		s.restart()
		s.joined, s.index = first(strings.TrimSpace(v.Name), "iPhone"), 0
		s.mu.Unlock()
		reply(w, map[string]any{"patches": len(patchSteps)})
	})
	// Waits until the patch is really on screen.
	m.HandleFunc("GET "+base+"next", func(w http.ResponseWriter, r *http.Request) {
		for end := time.Now().Add(8 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			s.mu.Lock()
			index, ready, done, failure := s.index, s.shown == s.index && time.Since(s.shownAt) >= settle, s.done, s.failure
			s.mu.Unlock()
			if done || failure != "" || ready || time.Now().After(end) {
				out := map[string]any{"index": index, "ready": ready && !done && failure == "", "done": done, "error": failure, "patches": len(patchSteps)}
				if index >= 0 && index < len(patchSteps) {
					out["step"] = patchSteps[index]
				}
				reply(w, out)
				return
			}
		}
	})
	m.HandleFunc("POST "+base+"reading", func(w http.ResponseWriter, r *http.Request) {
		var v Reading
		if !read(w, r, &v) {
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.done || v.Index != s.index || s.index != s.shown {
			fail(w, http.StatusConflict, "That patch isn't on the screen now.", nil)
			return
		}
		s.readings = append(s.readings, v)
		if s.index++; s.index == len(patchSteps) {
			s.finish()
		}
		reply(w, true)
	})
	m.HandleFunc("POST "+base+"stop", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		if s.restart(); true {
			s.joined = ""
		}
		s.mu.Unlock()
		reply(w, true)
	})
	return m
}

func (s *Session) finish() {
	points, white, err := fromReadings(s.readings)
	if err != nil {
		s.failure = err.Error()
		return
	}
	s.done = true
	s.app.change(func(c *Config) {
		old, had := c.Screens[s.screen]
		if !had {
			old = ScreenSetup{Target: "2.2", Tint: 100, Strength: 100}
		}
		old.Screen, old.How, old.Points, old.White, old.Measured = s.screen, "camera", points, white, time.Now().Format(time.RFC3339)
		c.Screens[s.screen] = old
	})
}

func (s *Session) routes(m *http.ServeMux) {
	m.HandleFunc("GET /api/screen", func(w http.ResponseWriter, r *http.Request) {
		c := s.app.settings()
		gamma := map[string]float64{}
		curves := map[string]Ramp{}
		for id, x := range c.Screens {
			gamma[id], curves[id] = gammaOf(x.Points[1]), x.ramp()
		}
		reply(w, map[string]any{"screens": screenList(), "setups": c.Screens, "gamma": gamma, "curves": curves})
	})
	m.HandleFunc("POST /api/screen/session", func(w http.ResponseWriter, r *http.Request) {
		var v struct {
			Screen string
			Phone  bool
		}
		if !read(w, r, &v) {
			return
		}
		if err := setRamp(v.Screen, plainRamp()); err != nil { // measured without any correction
			fail(w, 500, err.Error(), err)
			return
		}
		if err := s.begin(v.Screen); err != nil {
			fail(w, 500, "The phone can't reach this PC: it isn't on a network.", err)
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		reply(w, map[string]any{"url": s.url, "patches": patchSteps})
	})
	m.HandleFunc("GET /api/screen/session", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.seen = time.Now()
		reply(w, map[string]any{"open": s.server != nil, "joined": s.joined, "index": s.index, "done": s.done, "error": s.failure})
	})
	m.HandleFunc("POST /api/screen/shown", func(w http.ResponseWriter, r *http.Request) {
		var v struct{ Index int }
		if !read(w, r, &v) {
			return
		}
		s.mu.Lock()
		s.shown, s.shownAt, s.seen = v.Index, time.Now(), time.Now()
		s.mu.Unlock()
		reply(w, true)
	})
	m.HandleFunc("DELETE /api/screen/session", func(w http.ResponseWriter, r *http.Request) {
		s.end()
		reply(w, true)
	})
	// Try shows a setup for 20 seconds; it goes away by itself unless it is saved. A bad one can't lock anyone out.
	m.HandleFunc("POST /api/screen/try", func(w http.ResponseWriter, r *http.Request) {
		var v ScreenSetup
		if !read(w, r, &v) {
			return
		}
		ramp := plainRamp()
		if v.On {
			ramp = v.ramp()
		}
		if err := setRamp(v.Screen, ramp); err != nil {
			fail(w, 500, err.Error(), err)
			return
		}
		const long = 20 * time.Second
		s.mu.Lock()
		until := time.Now().Add(long)
		s.trying, s.tried = until, v.Screen
		s.mu.Unlock()
		time.AfterFunc(long, func() {
			s.mu.Lock()
			mine := s.trying.Equal(until)
			s.mu.Unlock()
			if mine {
				s.restore(v.Screen)
			}
		})
		reply(w, map[string]any{"curve": ramp, "seconds": int(long / time.Second)})
	})
	m.HandleFunc("POST /api/screen/save", func(w http.ResponseWriter, r *http.Request) {
		var v ScreenSetup
		if !read(w, r, &v) {
			return
		}
		s.mu.Lock()
		s.trying = time.Time{}
		s.mu.Unlock()
		err := s.app.change(func(c *Config) { c.Screens[v.Screen] = v })
		if err == nil {
			err = s.restore(v.Screen)
		}
		if err != nil {
			fail(w, 500, err.Error(), err)
			return
		}
		reply(w, true)
	})
}

func (s *Session) restore(screen string) error {
	if x := s.app.settings().Screens[screen]; x.On {
		return setRamp(screen, x.ramp())
	}
	return setRamp(screen, plainRamp())
}
