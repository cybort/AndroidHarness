package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var tinyWasm = []byte{0, 97, 115, 109, 1, 0, 0, 0, 1, 4, 1, 96, 0, 0, 3, 2, 1, 0, 7, 10, 1, 6, 95, 115, 116, 97, 114, 116, 0, 0, 10, 4, 1, 2, 0, 11}

func testWasmTool(b []byte) Tool {
	return Tool{Backend: "wazero", Name: "sandbox_test", Description: "WASI command", WASM: &WASMOptions{SHA256: fmt.Sprintf("%x", sha256.Sum256(b)), MemoryMB: 64}, Schema: Obj{"type": "object", "properties": Obj{}}, Timeout: 1, Enabled: true, AllowModel: true, Expose: true}
}
func TestWASMImportAndAccess(t *testing.T) {
	a, e := newApp(t.TempDir(), "sessions.json")
	if e != nil {
		t.Fatal(e)
	}
	q := testWasmTool(tinyWasm)
	wrong := q
	wrong.WASM = &WASMOptions{SHA256: strings.Repeat("0", 64)}
	if e = a.importModule(wrong, tinyWasm); e == nil {
		t.Fatal("wrong digest accepted")
	}
	if e = a.importModule(q, tinyWasm); e != nil {
		t.Fatal(e)
	}
	c := a.config()
	tool := c.Tools[0]
	if tool.Enabled || tool.AllowModel || tool.Expose {
		t.Fatal("import granted permissions")
	}
	if filepath.Dir(tool.WASM.Module) != filepath.Join(a.dir, "wasm-modules") {
		t.Fatal(tool.WASM.Module)
	}
	if e = a.importModule(q, tinyWasm); e == nil {
		t.Fatal("duplicate accepted")
	}
	for _, channel := range []string{"gui", "model", "mcp"} {
		if _, e = execTool(context.Background(), c, q.Name, Obj{}, a.dir, channel); e == nil {
			t.Fatal("unapproved tool", channel)
		}
	}
	yes, no := true, false
	if e = a.setToolAccess(ToolAccess{Name: q.Name, SHA256: wrong.WASM.SHA256, Enabled: &yes, AllowModel: &yes, Expose: &yes}); e == nil {
		t.Fatal("stale digest accepted")
	}
	access := ToolAccess{Name: q.Name, SHA256: q.WASM.SHA256, Enabled: &yes, AllowModel: &no, Expose: &yes}
	e = a.setToolAccess(access)
	if !wasmAvailable() {
		if e == nil {
			t.Fatal("unavailable backend granted")
		}
		return
	}
	if e != nil {
		t.Fatal(e)
	}
	c = a.config()
	if _, e = execTool(context.Background(), c, q.Name, Obj{}, a.dir, "model"); e == nil {
		t.Fatal("model permission bypass")
	}
	if _, e = execTool(context.Background(), c, q.Name, Obj{}, a.dir, "mcp"); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(tool.WASM.Module, append(append([]byte{}, tinyWasm...), 0), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = execTool(context.Background(), c, q.Name, Obj{}, a.dir, "mcp"); e == nil || !strings.Contains(e.Error(), "INTEGRITY") {
		t.Fatal(e)
	}
}
func TestWASMNoNativeFallback(t *testing.T) {
	q := testWasmTool(tinyWasm)
	q.WASM.Module = filepath.Join(t.TempDir(), "guest.wasm")
	if e := os.WriteFile(q.WASM.Module, tinyWasm, 0600); e != nil {
		t.Fatal(e)
	}
	q.Command = "sh"
	if _, e := executeRegistered(context.Background(), q, nil, Obj{}, "."); e == nil {
		t.Fatal("hybrid tool accepted")
	}
	q.Command = ""
	if !wasmAvailable() {
		if _, e := executeRegistered(context.Background(), q, nil, Obj{}, "."); e != errWASMUnavailable {
			t.Fatal(e)
		}
	}
	q.Backend = "auto"
	if _, e := executeRegistered(context.Background(), q, nil, Obj{}, "."); e == nil {
		t.Fatal("implicit backend accepted")
	}
}
func TestWASMCancelAndMemory(t *testing.T) {
	if !wasmAvailable() {
		t.Skip("wazero tag required")
	}
	// _start loops forever. Runtime must close when context expires.
	b := append(append([]byte{}, tinyWasm[:30]...), 10, 9, 1, 7, 0, 3, 64, 12, 0, 11, 11)
	q := testWasmTool(b)
	q.WASM.Module = filepath.Join(t.TempDir(), "loop.wasm")
	if e := os.WriteFile(q.WASM.Module, b, 0600); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	now := time.Now()
	_, e := executeRegistered(ctx, q, nil, Obj{}, ".")
	if e == nil || ctx.Err() == nil || time.Since(now) > 3*time.Second {
		t.Fatal(e)
	}
}

func TestWASMGuestFixture(t *testing.T) {
	if !wasmAvailable() {
		t.Skip("wazero tag required")
	}
	p := os.Getenv("KEEL_WASI_FIXTURE")
	if p == "" {
		t.Skip("compile examples/wasi-guest first")
	}
	b, e := os.ReadFile(p)
	if e != nil {
		t.Fatal(e)
	}
	a, e := newApp(t.TempDir(), "sessions.json")
	if e != nil {
		t.Fatal(e)
	}
	q := testWasmTool(b)
	q.Timeout = 10
	q.Schema = Obj{"type": "object", "properties": Obj{"text": Obj{"type": "string"}}}
	t.Setenv("KEEL_HOST_PROBE", "not a guest env")
	if e = a.importModule(q, b); e != nil {
		t.Fatal(e)
	}
	yes := true
	if e = a.setToolAccess(ToolAccess{Name: q.Name, SHA256: q.WASM.SHA256, Enabled: &yes, AllowModel: &yes, Expose: &yes}); e != nil {
		t.Fatal(e)
	}
	c := a.config()
	out, e := execTool(context.Background(), c, q.Name, Obj{"text": "hello"}, a.dir, "mcp")
	if e != nil || !strings.Contains(out, "WASI:{\"text\":\"hello\"}") {
		t.Fatal(out, e)
	}
	no := false
	if e = a.setToolAccess(ToolAccess{Name: q.Name, SHA256: q.WASM.SHA256, Enabled: &yes, AllowModel: &no, Expose: &yes}); e != nil {
		t.Fatal(e)
	}
	if _, e = execTurnTool(context.Background(), c, a.config(), q.Name, Obj{"text": "hello"}, a.dir); e == nil {
		t.Fatal("revoked model permission bypass")
	}
}
func TestWASMMemoryLimit(t *testing.T) {
	if !wasmAvailable() {
		t.Skip("wazero tag required")
	}
	// One initial 128-page (8 MiB) memory, with 1 MiB host limit.
	b := append(append(append([]byte{}, tinyWasm[:18]...), 5, 4, 1, 0, 128, 1), tinyWasm[18:]...)
	q := testWasmTool(b)
	q.WASM.MemoryMB = 1
	q.WASM.Module = filepath.Join(t.TempDir(), "large.wasm")
	if e := os.WriteFile(q.WASM.Module, b, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := executeRegistered(context.Background(), q, nil, Obj{}, "."); e == nil {
		t.Fatal("memory limit ignored")
	}
}
