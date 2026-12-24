package main

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"sync"
	"time"
)

type Terminal struct {
	mu       sync.Mutex
	id, sid  string
	p        terminalProcess
	output   []byte
	base     int64
	exitedAt time.Time
	exit     string
}
type terminalProcess interface {
	io.Reader
	io.Writer
	Resize(uint16, uint16) error
	Wait() error
	Close() error
}

func shellPath() string {
	if runtime.GOOS == "windows" {
		if p := os.Getenv("COMSPEC"); p != "" {
			return p
		}
		return "cmd.exe"
	}
	if p := os.Getenv("SHELL"); p != "" {
		return p
	}
	if runtime.GOOS == "android" {
		return "/system/bin/sh"
	}
	return "/bin/sh"
}
func (a *App) terminalStart(sid string) (Obj, error) {
	s, e := a.get(sid)
	if e != nil {
		return nil, e
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sessions[sid] == nil {
		return nil, errors.New("session deleted")
	}
	// Keep final output available to late polls until a new PTY needs the slot.
	var oldest time.Time
	var evict string
	for id, t := range a.terminals {
		t.mu.Lock()
		exited := t.exitedAt
		t.mu.Unlock()
		if !exited.IsZero() {
			if oldest.IsZero() || exited.Before(oldest) {
				oldest, evict = exited, id
			}
		} else if t.sid == sid {
			return Obj{"id": t.id}, nil
		}
	}
	full := len(a.terminals) >= 16
	if full && evict == "" {
		return nil, errors.New("terminal limit reached")
	}
	p, e := newTerminal(s.Cwd, shellPath(), 80, 24)
	if e != nil {
		return nil, e
	}
	if full {
		delete(a.terminals, evict)
	}
	t := &Terminal{id: uid(), sid: sid, p: p}
	a.terminals[t.id] = t
	go t.collect()
	return Obj{"id": t.id}, nil
}
func (t *Terminal) collect() {
	b := make([]byte, 8192)
	for {
		n, e := t.p.Read(b)
		if n > 0 {
			t.mu.Lock()
			t.output = append(t.output, b[:n]...)
			if len(t.output) > 1<<20 {
				d := len(t.output) - (1 << 20)
				t.base += int64(d)
				t.output = append([]byte(nil), t.output[d:]...)
			}
			t.mu.Unlock()
		}
		if e != nil {
			break
		}
	}
	e := t.p.Wait()
	t.mu.Lock()
	t.exitedAt = time.Now()
	if e != nil {
		t.exit = e.Error()
	}
	t.mu.Unlock()
	_ = t.p.Close()
}
func (a *App) terminalGet(id string) *Terminal {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.terminals[id]
}
func (a *App) terminalAction(path string, p Obj) (Obj, error) {
	if path == "terminal/start" {
		return a.terminalStart(str(p["id"]))
	}
	t := a.terminalGet(str(p["id"]))
	if t == nil {
		return nil, errors.New("unknown terminal")
	}
	switch path {
	case "terminal/input":
		b, e := base64.StdEncoding.DecodeString(str(p["data"]))
		if e != nil {
			return nil, e
		}
		if len(b) > 65536 {
			return nil, errors.New("input too large")
		}
		_, e = t.p.Write(b)
		return Obj{"ok": e == nil}, e
	case "terminal/resize":
		cols, _ := p["cols"].(float64)
		rows, _ := p["rows"].(float64)
		if cols < 1 || cols > 500 || rows < 1 || rows > 500 {
			return nil, errors.New("invalid terminal dimensions")
		}
		return Obj{"ok": true}, t.p.Resize(uint16(cols), uint16(rows))
	case "terminal/close":
		a.mu.Lock()
		delete(a.terminals, t.id)
		a.mu.Unlock()
		return Obj{"ok": true}, t.p.Close()
	}
	return nil, errors.New("unknown terminal method")
}
func (a *App) terminalOutput(w http.ResponseWriter, r *http.Request) {
	t := a.terminalGet(r.URL.Query().Get("id"))
	if t == nil {
		fail(w, errors.New("unknown terminal"))
		return
	}
	var cursor int64
	fmt.Sscan(r.URL.Query().Get("cursor"), &cursor)
	t.mu.Lock()
	lost := cursor < t.base || cursor > t.base+int64(len(t.output))
	if lost {
		cursor = t.base
	}
	out := Obj{"data": base64.StdEncoding.EncodeToString(t.output[cursor-t.base:]), "next": t.base + int64(len(t.output)), "lost": lost, "done": !t.exitedAt.IsZero(), "exit": t.exit}
	t.mu.Unlock()
	write(w, out)
}
func (a *App) closeTerminals(sid string) {
	for id, t := range a.terminals {
		if t.sid == sid {
			delete(a.terminals, id)
			_ = t.p.Close()
		}
	}
}
