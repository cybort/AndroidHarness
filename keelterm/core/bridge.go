//go:build androidbridge && cgo

package main

/*
#include <stdlib.h>
*/
import "C"
import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"time"
	"unsafe"
)

// A C ABI for embedding the same runtime in a native Android Service. Returned strings are owned by the caller.
var bridge struct {
	sync.Mutex
	app     *App
	cancel  context.CancelFunc
	done    chan error
	stopped bool
}

func bridgeResult(v Obj) *C.char { b, _ := json.Marshal(v); return C.CString(string(b)) }

//export KeelStart
func KeelStart(dir *C.char) *C.char {
	bridge.Lock()
	defer bridge.Unlock()
	if bridge.app != nil {
		return bridgeResult(Obj{"error": "already running"})
	}
	if dir == nil {
		return bridgeResult(Obj{"error": "data directory required"})
	}
	d, e := filepath.Abs(C.GoString(dir))
	if e != nil {
		return bridgeResult(Obj{"error": e.Error()})
	}
	a, e := newApp(d, "sessions.json")
	if e != nil {
		return bridgeResult(Obj{"error": e.Error()})
	}
	a.embedded = true
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan string, 1)
	done := make(chan error, 1)
	go func() { done <- a.serveGUIContext(ctx, 0, true, func(url string) { ready <- url }) }()
	select {
	case url := <-ready:
		bridge.app = a
		bridge.cancel = cancel
		bridge.done = done
		bridge.stopped = false
		return bridgeResult(Obj{"url": url, "token": a.token, "storage": a.db.kind()})
	case e := <-done:
		cancel()
		if e == nil {
			e = errors.New("server ended before ready")
		}
		return bridgeResult(Obj{"error": e.Error()})
	case <-time.After(5 * time.Second):
		cancel()
		return bridgeResult(Obj{"error": "start timeout"})
	}
}

//export KeelStop
func KeelStop() *C.char {
	bridge.Lock()
	defer bridge.Unlock()
	if bridge.app == nil {
		return bridgeResult(Obj{"ok": true})
	}
	bridge.cancel()
	if !bridge.stopped {
		select {
		case <-bridge.done:
			bridge.stopped = true
		case <-time.After(5 * time.Second):
			return bridgeResult(Obj{"error": "stop timeout"})
		}
	}
	a := bridge.app
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		a.mu.Lock()
		n := len(a.running)
		if a.collabWorkflow!=nil{n++}
		a.mu.Unlock()
		if n == 0 {
			bridge.app = nil
			return bridgeResult(Obj{"ok": true})
		}
		time.Sleep(20 * time.Millisecond)
	}
	return bridgeResult(Obj{"error": "active turns did not finish"})
}

//export KeelFree
func KeelFree(p *C.char) { C.free(unsafe.Pointer(p)) }
