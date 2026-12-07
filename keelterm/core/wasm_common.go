package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const maxWASMBytes = 8 * 1024 * 1024
const maxWASMInput = 64 * 1024

var errWASMUnavailable = errors.New("SANDBOX_UNAVAILABLE: build with -modfile=wazero.mod -tags=wazero; native fallback denied")
var wasmSlots = make(chan struct{}, 2)

type WASMOptions struct {
	InputPaths []string `json:"inputPaths,omitempty"`
	Module     string   `json:"module"`
	SHA256     string   `json:"sha256"`
	MemoryMB   int      `json:"memoryMB,omitempty"`
}

func validateWASM(w *WASMOptions) error {
	if w == nil {
		return errors.New("missing wasm configuration")
	}
	if len(w.InputPaths) > 16 {
		return errors.New("too many WASI snapshot inputs")
	}
	seen := map[string]bool{}
	for _, p := range w.InputPaths {
		v, e := canonicalRelative(p)
		if e != nil || v != p || seen[p] {
			return errors.New("invalid or duplicate WASI snapshot path")
		}
		seen[p] = true
	}
	if !filepath.IsAbs(w.Module) || strings.ContainsRune(w.Module, 0) || strings.Contains(w.Module, "{{") || !strings.EqualFold(filepath.Ext(w.Module), ".wasm") {
		return errors.New("wasm module must be a fixed absolute .wasm path")
	}
	if b, e := hex.DecodeString(w.SHA256); e != nil || len(b) != sha256.Size {
		return errors.New("wasm sha256 must contain 64 hex digits")
	}
	if w.MemoryMB != 0 && (w.MemoryMB < 1 || w.MemoryMB > 64) {
		return errors.New("wasm memoryMB must be 1..64 (0 defaults to 64)")
	}
	return nil
}
func (w WASMOptions) pages() uint32 {
	n := w.MemoryMB
	if n == 0 {
		n = 64
	}
	return uint32(n * 16)
}
func readWASM(w WASMOptions) ([]byte, error) {
	if err := validateWASM(&w); err != nil {
		return nil, err
	}
	// The operator owns the path; do not accept streams or device files.
	info, err := os.Stat(w.Module)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxWASMBytes {
		return nil, errors.New("wasm module must be a regular file <=8 MiB")
	}
	f, err := os.Open(w.Module)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("wasm module is not a regular file")
	}
	b, err := io.ReadAll(io.LimitReader(f, maxWASMBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxWASMBytes {
		return nil, errors.New("wasm module too large")
	}
	if len(b) < 8 || string(b[:8]) != "\x00asm\x01\x00\x00\x00" {
		return nil, errors.New("expected core WebAssembly v1 module")
	}
	h := sha256.Sum256(b)
	if !strings.EqualFold(hex.EncodeToString(h[:]), w.SHA256) {
		return nil, errors.New("WASM_INTEGRITY_ERROR: sha256 mismatch; re-register explicitly")
	}
	return b, nil
}
func wasmInput(argv []string, args Obj) ([]byte, error) {
	if len(argv) > 256 {
		return nil, errors.New("too many WASM arguments")
	}
	n := 0
	for _, arg := range argv {
		n += len(arg) + 1
		if strings.ContainsRune(arg, 0) || n > maxWASMInput {
			return nil, errors.New("invalid or oversized WASM argv")
		}
	}
	if args == nil {
		args = Obj{}
	}
	b, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	if len(b)+1+n > maxWASMInput {
		return nil, errors.New("WASM JSON stdin exceeds 64 KiB")
	}
	return append(b, '\n'), nil
}
func executeWASM(ctx context.Context, t Tool, argv []string, args Obj) (string, error) {
	if len(t.WASM.InputPaths) > 0 && !snapshotMatches(ctx, t.WASM.InputPaths) {
		return "", policyError("POLICY_DENIED", "WASI snapshot requires explicit session-scoped input approval")
	}
	if !wasmAvailable() {
		return "", errWASMUnavailable
	}
	if e := ctx.Err(); e != nil {
		return "", e
	}
	select {
	case wasmSlots <- struct{}{}:
		defer func() { <-wasmSlots }()
	default:
		return "", errors.New("WASM_BUSY: concurrent job limit reached")
	}
	input, e := wasmInput(argv, args)
	if e != nil {
		return "", e
	}
	b, e := readWASM(*t.WASM)
	if e != nil {
		return "", e
	}
	if e = ctx.Err(); e != nil {
		return "", e
	}
	out, stderr := &capped{n: 128 * 1024}, &capped{n: 128 * 1024}
	e = runWASM(ctx, b, t.WASM.pages(), append([]string{t.Name}, argv...), input, out, stderr)
	v := out.String()
	if stderr.b.Len() > 0 {
		v += "\n[stderr]\n" + stderr.String()
	}
	if ctx.Err() != nil {
		return v, ctx.Err()
	}
	if e != nil {
		return v, fmt.Errorf("wazero: %w", e)
	}
	return v, nil
}
