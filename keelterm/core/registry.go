package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
)

// UI token only. Registration never silently replaces an existing tool or
// grants model/MCP access. The caller must explicitly enable access afterward.
func (a *App) registerTool(t Tool) error {
	if t.backend() != "wazero" {
		return errors.New("this registration endpoint accepts only wazero tools")
	}
	if e := validateToolBackend(t); e != nil {
		return e
	}
	if _, e := readWASM(*t.WASM); e != nil {
		return e
	}
	t.Enabled = false
	t.AllowModel = false
	t.Expose = false
	a.mu.Lock()
	defer a.mu.Unlock()
	c := clone(a.cfg)
	c.Tools = append(c.Tools, t)
	if e := validateConfig(c); e != nil {
		return e
	}
	return a.saveConfigLocked(c)
}

// All flags are mandatory, and digest protects against a stale UI granting
// access to a replaced module. It cannot change command, module, or limits.
type ToolAccess struct {
	Name       string `json:"name"`
	SHA256     string `json:"sha256"`
	Enabled    *bool  `json:"enabled"`
	AllowModel *bool  `json:"allowModel"`
	Expose     *bool  `json:"exposeMcp"`
}

func (a *App) setToolAccess(r ToolAccess) error {
	if r.Enabled == nil || r.AllowModel == nil || r.Expose == nil {
		return errors.New("all access flags required")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	c := clone(a.cfg)
	for i := range c.Tools {
		t := &c.Tools[i]
		if t.Name != r.Name {
			continue
		}
		if t.backend() != "wazero" || t.WASM == nil || !strings.EqualFold(t.WASM.SHA256, r.SHA256) {
			return errors.New("tool identity changed; refresh before granting access")
		}
		if *r.Enabled && !wasmAvailable() {
			return errWASMUnavailable
		}
		t.Enabled = *r.Enabled
		t.AllowModel = *r.AllowModel && *r.Enabled
		t.Expose = *r.Expose && *r.Enabled
		return a.saveConfigLocked(c)
	}
	return fmt.Errorf("unknown tool %q", r.Name)
}

// The profile dialog posts empty arrays for omitted lists. Only normalize
// these lists: an explicit empty allowedTools denies all tools.
func canonicalProfileLists(c Config) Config {
	if len(c.Identities) == 0 {
		c.Identities = nil
	}
	if len(c.Workspaces) == 0 {
		c.Workspaces = nil
	}
	return c
}

func (a *App) saveConfigLocked(c Config) error {
	c = canonicalProfileLists(c)
	for i := range c.Identities {
		for _, old := range a.cfg.Identities {
			if c.Identities[i].ID == old.ID {
				next := clone(c.Identities[i])
				next.Revision = old.Revision
				if !reflect.DeepEqual(next, old) {
					c.Identities[i].Revision = old.Revision + 1
				} else {
					c.Identities[i].Revision = old.Revision
				}
			}
		}
	}
	c.PolicyRevision = a.cfg.PolicyRevision
	if !reflect.DeepEqual(c, canonicalProfileLists(a.cfg)) {
		if c.PolicyRevision == ^uint64(0) {
			return errors.New("policy revision exhausted")
		}
		c.PolicyRevision++
	}
	if e := writeJSON(filepath.Join(a.dir, "config.json"), c); e != nil {
		return e
	}
	changed := c.PolicyRevision != a.cfg.PolicyRevision
	a.cfg = c
	if changed {
		a.clearVisualSessionLocked("")
		a.clearVisualMCPSessionLocked("")
 if a.scheduleActive!=nil{a.scheduleActive.cancel()}
		a.collabPending=nil
		a.collabScopes=nil
		if a.collabWorkflow!=nil{a.collabWorkflow.Cancel()}
		for _, cancel := range a.running {
			cancel()
		}
		for _, p := range a.peers {
			p.close()
		}
		a.peers = map[string]*Peer{}
		for _, p := range a.permissions {
			select {
			case p.answer <- "":
			default:
			}
		}
	}
	a.signal()
	return nil
}

// Import through the authenticated operator GUI. Store immutable-by-digest copies,
// never accept a path from the uploaded file name. Every execution rechecks the digest.
func (a *App) importModule(t Tool, raw []byte) error {
	if len(raw) < 8 || len(raw) > maxWASMBytes || string(raw[:8]) != "\x00asm\x01\x00\x00\x00" {
		return errors.New("expected a core WebAssembly v1 module <=8 MiB")
	}
	if !nameRE.MatchString(t.Name) || t.Name == "platform_info" {
		return errors.New("invalid tool name")
	}
	if t.WASM == nil {
		t.WASM = &WASMOptions{}
	}
	h := sha256.Sum256(raw)
	digest := hex.EncodeToString(h[:])
	if !strings.EqualFold(t.WASM.SHA256, digest) {
		return errors.New("upload digest does not match approval")
	}
	t.Backend = "wazero"
	t.Command = ""
	t.Enabled = false
	t.AllowModel = false
	t.Expose = false
	dir := filepath.Join(a.dir, "wasm-modules")
	t.WASM.Module = filepath.Join(dir, digest+".wasm")
	if e := validateToolBackend(t); e != nil {
		return e
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	c := clone(a.cfg)
	c.Tools = append(c.Tools, t)
	if e := validateConfig(c); e != nil {
		return e
	}
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, ".upload-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(raw); e != nil {
		f.Close()
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	if _, e = os.Stat(t.WASM.Module); e == nil {
		if _, e = readWASM(*t.WASM); e != nil {
			return e
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	} else if e = os.Rename(f.Name(), t.WASM.Module); e != nil {
		return e
	}
	return a.saveConfigLocked(c)
}
