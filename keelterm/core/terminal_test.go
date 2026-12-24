package main

import (
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"
)

func startPTY(t *testing.T, a *App, sid string) string {
	t.Helper()
	r, err := a.terminalStart(sid)
	if err != nil {
		t.Fatal(err)
	}
	id := str(r["id"])
	p := a.terminalGet(id).p
	t.Cleanup(func() { _ = p.Close() })
	return id
}

func exitPTY(t *testing.T, a *App, id string) {
	t.Helper()
	term := a.terminalGet(id)
	if _, err := term.p.Write([]byte("printf 'FINAL_%s' OK; exit 7\n")); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		term.mu.Lock()
		done := !term.exitedAt.IsZero()
		term.mu.Unlock()
		if done {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("PTY exit timeout")
}

func TestPTYRestart(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires Linux PTY")
	}
	t.Setenv("SHELL", "/bin/sh")
	a := appTest(t)
	s, _ := a.create(a.dir, "local", "x", nil)
	id := startPTY(t, a, s.ID)
	exitPTY(t, a, id)
	next := startPTY(t, a, s.ID)
	if next == id {
		t.Fatal("restart returned the exited PTY")
	}
	if startPTY(t, a, s.ID) != next {
		t.Fatal("live PTY was not reused")
	}
	w := httptest.NewRecorder()
	a.terminalOutput(w, httptest.NewRequest("GET", "/terminal/output?id="+id, nil))
	var out Obj
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	data, err := base64.StdEncoding.DecodeString(str(out["data"]))
	if err != nil || !strings.Contains(string(data), "FINAL_OK") || out["done"] != true || out["exit"] != "exit status 7" {
		t.Fatalf("missing final output: %s", w.Body.String())
	}
}

func TestPTYCapacity(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires Linux PTY")
	}
	t.Setenv("SHELL", "/bin/sh")
	a := appTest(t)
	var exited [16]string
	for i := range exited {
		s, _ := a.create(a.dir, "local", "x", nil)
		exited[i] = startPTY(t, a, s.ID)
		exitPTY(t, a, exited[i])
	}
	for i := 0; i < 16; i++ {
		s, _ := a.create(a.dir, "local", "x", nil)
		startPTY(t, a, s.ID)
		if a.terminalGet(exited[i]) != nil || len(a.terminals) != 16 {
			t.Fatalf("expected only the oldest exit reclaimed at start %d", i+1)
		}
	}
	s, _ := a.create(a.dir, "local", "x", nil)
	if _, err := a.terminalStart(s.ID); err == nil || err.Error() != "terminal limit reached" {
		t.Fatalf("expected live PTY limit, got %v", err)
	}
}
