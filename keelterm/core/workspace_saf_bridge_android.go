//go:build android && androidbridge && cgo

package main

/*
#include <stdint.h>
#include <stdlib.h>
typedef char *(*keel_saf_callback)(const char *data, uintptr_t len);
static inline char *saf_call(void *fn, const char *data, uintptr_t len) {
    return ((keel_saf_callback)fn)(data, len);
}
*/
import "C"
import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"
	"unsafe"
)

type safNative struct{ callback unsafe.Pointer }

var safBootstrap struct {
	sync.Mutex
	callback unsafe.Pointer
}

var safOperations sync.Map

type safOperation struct {
	ctx       context.Context
	op, value string
	recheck   func() error
	used      bool // accessed exclusively by the synchronous resolver callback
	result    string
	err       error
}

func attachEmbeddedSaf(a *App) {
	safBootstrap.Lock()
	defer safBootstrap.Unlock()
	if safBootstrap.callback != nil {
		a.saf = safNative{safBootstrap.callback}
	}
}

//export KeelInstallSaf
func KeelInstallSaf(callback unsafe.Pointer) {
	safBootstrap.Lock()
	safBootstrap.callback = callback
	safBootstrap.Unlock()
}

type safResponse struct {
	Token    string `json:"token"`
	Writable bool   `json:"writable"`
	Error    string `json:"error"`
}

func (b safNative) call(req Obj) (safResponse, error) {
	data, err := json.Marshal(req)
	if err != nil {
		return safResponse{}, err
	}
	p := C.CBytes(data)
	defer C.free(p)
	out := C.saf_call(b.callback, (*C.char)(p), C.uintptr_t(len(data)))
	if out == nil {
		return safResponse{}, errors.New("SAF bridge unavailable")
	}
	defer C.free(unsafe.Pointer(out))
	var r safResponse
	if err = json.Unmarshal([]byte(C.GoString(out)), &r); err != nil {
		return safResponse{}, errors.New("invalid SAF response")
	}
	if r.Error != "" {
		return safResponse{}, errors.New(r.Error)
	}
	return r, nil
}

func (b safNative) binding(ctx context.Context, key string) (string, bool, error) {
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	r, err := b.call(Obj{"action": "current", "workspace": key})
	return r.Token, r.Writable, err
}

func (b safNative) file(ctx context.Context, key, token, op, path, contents string, recheck func() error) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	id := uid()
	v := &safOperation{ctx: ctx, op: op, value: contents, recheck: recheck}
	safOperations.Store(id, v)
	defer safOperations.Delete(id)
	cancelDone := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(cancelDone)
		_, _ = b.call(Obj{"action": "cancel", "id": id})
	})
	defer func() {
		// The tracked turn must stay alive until an already-started cancellation
		// callback returns; the next embedded core may replace the JNI resolver.
		if !stop() {
			<-cancelDone
		}
	}()
	_, err := b.call(Obj{"action": op, "workspace": key, "token": token, "path": path, "id": id})
	if v.err != nil {
		return v.result, v.err
	}
	if !v.used && err == nil {
		err = errors.New("provider did not open a file")
	}
	return v.result, err
}

//export KeelSafCheck
func KeelSafCheck(id *C.char) C.int {
	v, ok := safOperations.Load(C.GoString(id))
	if !ok {
		return 0
	}
	o := v.(*safOperation)
	if o.ctx.Err() != nil || o.recheck() != nil {
		return 0
	}
	return 1
}

//export KeelSafUseFD
func KeelSafUseFD(id *C.char, fd C.int) C.int {
	v, ok := safOperations.Load(C.GoString(id))
	if !ok {
		return 0
	}
	o := v.(*safOperation)
	if o.used {
		return 0
	}
	o.used = true
	if o.err = o.ctx.Err(); o.err == nil {
		o.err = o.recheck()
	}
	if o.err == nil {
		o.result, o.err = safDescriptor(o.ctx, int(fd), o.op, o.value)
	}
	if o.err != nil {
		return 0
	}
	return 1
}

//export KeelSafWorkspaceList
func KeelSafWorkspaceList() *C.char {
	bridge.Lock()
	a := bridge.app
	stopping := bridge.drained != nil
	bridge.Unlock()
	if stopping {
		return bridgeResult(embeddedStoppingResult())
	}
	if a == nil {
		return bridgeResult(Obj{"error": "embedded core unavailable"})
	}
	workspaces := []Obj{}
	for _, w := range a.config().Workspaces {
		workspaces = append(workspaces, Obj{"id": w.ID, "name": w.Name, "key": safWorkspaceKey(w)})
	}
	return bridgeResult(Obj{"workspaces": workspaces})
}
