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
	done    chan struct{}
	drained chan struct{} // non-nil while shutdown is draining
}

func bridgeResult(v Obj) *C.char { b, _ := json.Marshal(v); return C.CString(string(b)) }

//export KeelStart
func KeelStart(dir *C.char) *C.char {
	if dir == nil {
		return bridgeResult(Obj{"error": "data directory required"})
	}
	return bridgeResult(startEmbedded(C.GoString(dir)))
}

func startEmbedded(dir string) Obj {
	bridge.Lock()
	defer bridge.Unlock()
	if bridge.drained != nil {
		return embeddedStoppingResult()
	}
	if bridge.app != nil {
		return Obj{"error": "already running"}
	}
	d, e := filepath.Abs(dir)
	if e != nil {
		return Obj{"error": e.Error()}
	}
	a, e := newApp(d, "sessions.json")
	if e != nil {
		return Obj{"error": e.Error()}
	}
	a.embedded = true
	attachEmbeddedSaf(a)
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan string, 1)
	result := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		result <- a.serveGUIContext(ctx, 0, true, func(url string) { ready <- url })
	}()
	bridge.app, bridge.cancel, bridge.done = a, cancel, done
	select {
	case url := <-ready:
		return Obj{"url": url, "token": a.token, "storage": a.db.kind()}
	case e := <-result:
		cancel()
		bridge.app, bridge.cancel, bridge.done = nil, nil, nil
		if e == nil {
			e = errors.New("server ended before ready")
		}
		return Obj{"error": e.Error()}
	case <-time.After(5 * time.Second):
		startEmbeddedDrainLocked()
		return Obj{"error": "start timeout", "stopping": true}
	}
}

func embeddedStoppingResult() Obj {
	return Obj{"error": "KeelTerm is still stopping; retry after the provider operation ends", "stopping": true}
}

// startEmbeddedDrainLocked owns the runtime slot until all HTTP handlers and
// detached turns are finished. A provider's synchronous create can outlive a
// bounded stop call; the slot must then clear itself on completion, not depend
// on the caller issuing stop a second time.
func startEmbeddedDrainLocked() chan struct{} {
	if bridge.drained != nil {
		return bridge.drained
	}
	a, done := bridge.app, bridge.done
	drained := make(chan struct{})
	bridge.drained = drained
	bridge.cancel()
	go func() {
		<-done // HTTP handler admission and synchronous handlers have drained
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for {
			a.mu.Lock()
			n := len(a.running) + len(a.collabActive)
			if a.collabWorkflow != nil {
				n++
			}
			a.mu.Unlock()
			if n == 0 {
				break
			}
			<-ticker.C
		}
		bridge.Lock()
		bridge.app, bridge.cancel, bridge.done, bridge.drained = nil, nil, nil, nil
		close(drained)
		bridge.Unlock()
	}()
	return drained
}

//export KeelStop
func KeelStop() *C.char { return bridgeResult(stopEmbedded(5 * time.Second)) }

func stopEmbedded(wait time.Duration) Obj {
	bridge.Lock()
	if bridge.app == nil {
		bridge.Unlock()
		return Obj{"ok": true}
	}
	drained := startEmbeddedDrainLocked()
	bridge.Unlock()

	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-drained:
		return Obj{"ok": true}
	case <-timer.C:
		return embeddedStoppingResult()
	}
}

//export KeelFree
func KeelFree(p *C.char) { C.free(unsafe.Pointer(p)) }
