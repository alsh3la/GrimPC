// Grim PC Health: what changed on this PC, sound devices that stay put, a look inside programs before running them,
// and a screen that shows the right light. One file; its window is an Edge (or Chrome) app window on 127.0.0.1.
package main

import (
	"embed"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

//go:embed web
var files embed.FS

// Set by the release build.
var version = "dev"

const (
	addr   = "127.0.0.1:55190"
	origin = "http://" + addr
	marker = "grim-pc-health"
)

// Windows can have wrong types in its registry (.js as text/plain), which stops the window from loading.
var types = map[string]string{".html": "text/html; charset=utf-8", ".js": "text/javascript; charset=utf-8", ".css": "text/css; charset=utf-8",
	".svg": "image/svg+xml", ".png": "image/png", ".ico": "image/x-icon", ".json": "application/json"}

func handler(app *App, opened func()) http.Handler {
	root, err := fs.Sub(files, "web")
	if err != nil {
		panic(err)
	}
	server := http.FileServerFS(root)
	api := app.routes()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Only this address: a web page that points its own name at 127.0.0.1 gets nothing.
		if r.Host != addr {
			http.Error(w, "Not found", http.StatusNotFound)
			return
		}
		if r.URL.Path == "/__alive" {
			io.WriteString(w, marker)
			return
		}
		if r.URL.Path == "/__open" { // the program was started again
			opened()
			return
		}
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			// Other sites can't send this header without permission, which this server never gives.
			if o := r.Header.Get("Origin"); r.Header.Get("X-Grim") != "1" || (o != "" && o != origin) {
				http.Error(w, "Forbidden", http.StatusForbidden)
				return
			}
			h.Set("Cache-Control", "no-store")
			api.ServeHTTP(w, r)
			return
		}
		if t := types[strings.ToLower(path.Ext(r.URL.Path))]; t != "" {
			h.Set("Content-Type", t)
		}
		h.Set("Cache-Control", "no-cache")
		server.ServeHTTP(w, r)
	})
}

func ask(p string) string {
	client := http.Client{Timeout: 2 * time.Second}
	res, err := client.Get(origin + p)
	if err != nil {
		return ""
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 64))
	return string(body)
}

func browser() string {
	for _, app := range []string{`Microsoft\Edge\Application\msedge.exe`, `Google\Chrome\Application\chrome.exe`} {
		for _, base := range []string{"ProgramFiles(x86)", "ProgramFiles", "LOCALAPPDATA"} {
			if dir := os.Getenv(base); dir != "" {
				if p := filepath.Join(dir, app); exists(p) {
					return p
				}
			}
		}
	}
	return ""
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// openWindow comes back when the window was closed, or at once when one is open already.
func openWindow(data string) error {
	exe := browser()
	if exe == "" {
		return exec.ErrNotFound
	}
	profile := filepath.Join(data, "Profile")
	if err := os.MkdirAll(profile, 0o700); err != nil {
		return err
	}
	err := exec.Command(exe, "--app="+origin+"/", "--user-data-dir="+profile, "--no-first-run", "--no-default-browser-check", "--disable-background-mode", "--window-size=1180,820").Run()
	for time.Sleep(2 * time.Second); exists(filepath.Join(profile, "lockfile")); time.Sleep(time.Second) {
	}
	return err
}

func listen(tries int) (l net.Listener, err error) {
	for i := 0; i < tries; i++ {
		if l, err = net.Listen("tcp", addr); err == nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	return
}

func main() {
	mode := ""
	if len(os.Args) > 1 {
		mode = os.Args[1]
	}
	switch mode {
	case "--inside": // in Windows Sandbox
		if len(os.Args) == 4 {
			inside(os.Args[2], os.Args[3])
		}
		return
	case "--admin": // started again as administrator for one job
		job, err := readJob(strings.Join(os.Args[2:], ""))
		if err == nil {
			err = adminWork(job)
		}
		if err != nil {
			os.Exit(2)
		}
		return
	}
	data := dataFolder()
	os.MkdirAll(data, 0o700)
	tries := 1
	if mode == "--takeover" { // started by the version before, which is about to end
		tries = 100
	}
	listener, err := listen(tries)
	if err != nil {
		if ask("/__alive") == marker {
			if mode != "--background" {
				ask("/__open")
			}
			return
		}
		message("Another program is using port 55190, so Grim PC Health can't start.\n\n" + err.Error())
		return
	}
	if f, err := os.Create(filepath.Join(data, "log.txt")); err == nil {
		log.SetOutput(f)
	}
	app := newApp(data)
	quit := make(chan struct{})
	var once sync.Once
	app.quit = func() { once.Do(func() { close(quit) }) }
	var windows sync.Mutex
	open := 0
	show := func() {
		windows.Lock()
		open++
		windows.Unlock()
		err := openWindow(data)
		if err == exec.ErrNotFound {
			message("Grim PC Health needs Microsoft Edge or Google Chrome.")
		}
		windows.Lock()
		open--
		last := open == 0
		windows.Unlock()
		if last && !app.needed() { // nothing to do in the background: closing the window ends it
			app.quit()
		}
	}
	go http.Serve(listener, handler(app, func() { go show() }))
	if mode != "--serve" {
		if exe, err := os.Executable(); err == nil {
			go func() { // what the last update left; the old version can take a moment to end
				for i := 0; i < 20 && exists(oldExe(exe)); i++ {
					os.Remove(oldExe(exe))
					time.Sleep(time.Second)
				}
			}()
			go dressWindows(filepath.Join(data, "Profile"), exe)
		}
		app.background()
		go startTray(app, func() { show() })
	}
	if mode == "" {
		go show()
	}
	<-quit
	app.close()
	removeTray()
}

// needed: something was asked to go on after the window is closed.
func (a *App) needed() bool {
	c := a.settings()
	for _, s := range c.Screens {
		if s.On {
			return true
		}
	}
	return c.Sound.On || autostartOn()
}
