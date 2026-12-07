package main

import (
	"context"
	"time"
)

type snapshotKey struct{}

func snapshotFromContext(ctx context.Context) map[string][]byte {
	v, _ := ctx.Value(snapshotKey{}).(map[string][]byte)
	return v
}
func snapshotMatches(ctx context.Context, paths []string) bool {
	v := snapshotFromContext(ctx)
	if len(v) != len(paths) {
		return false
	}
	for _, p := range paths {
		if _, ok := v[p]; !ok {
			return false
		}
	}
	return true
}
func (a *App) prepareSnapshot(ctx context.Context, s *Session, c Config, name, channel string) (context.Context, error) {
	var t *Tool
	for _, x := range c.Tools {
		if x.Name == name {
			y := x
			t = &y
			break
		}
	}
	if t == nil || t.WASM == nil || len(t.WASM.InputPaths) == 0 {
		return ctx, nil
	}
	if !t.Enabled || (channel == "model" && !t.AllowModel) || (channel != "gui" && channel != "model") {
		return ctx, policyError("POLICY_DENIED", "snapshot tool not allowed for origin")
	}
	if !c.Sandbox.FileTools || !fileBrokerAvailable() || !sessionToolAllowed(c, s, name) {
		return ctx, policyError("SANDBOX_UNAVAILABLE", "WASI input snapshot requires file broker and allowed tool")
	}
	rootID, e := workspaceRootID(s.Cwd)
	if e != nil {
		return ctx, e
	}
	out := map[string][]byte{}
	total := 0
	for _, p := range t.WASM.InputPaths {
		if protectedCorePath(s.Cwd, p, a.dir) {
			return ctx, policyError("POLICY_DENIED", "core private path")
		}
		op := "snapshot:" + name
		g, e := a.requestPath(ctx, s, c, op, p, channel, rootID, "")
		if e != nil {
			return ctx, e
		}
		a.mu.Lock()
		if ctx.Err() != nil || policyDigest(a.cfg) != policyDigest(c) || (g != "" && !pathMatches(a.grants[g], s, a.cfg, op, p, channel, rootID, time.Now())) {
			a.mu.Unlock()
			return ctx, policyError("POLICY_DENIED", "snapshot grant changed")
		}
		data, e := sandboxFile(s.Cwd, rootID, p, "workspace_read", "")
		a.mu.Unlock()
		if e != nil {
			return ctx, e
		}
		total += len(data)
		if total > 65536 {
			return ctx, policyError("POLICY_DENIED", "snapshot exceeds 64 KiB")
		}
		out[p] = []byte(data)
	}
	return context.WithValue(ctx, snapshotKey{}, out), nil
}
