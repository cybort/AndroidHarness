package main

import (
	"context"
	"path"
	"strings"
	"time"
)

func (a *App) extraToolDefs(c Config) []Obj {
	d := []Obj{}
	if c.Sandbox.ProgrammaticToolCalling {
		d = append(d, programDefinition())
	}
	schema := func(props Obj, req []any) Obj {
		return Obj{"type": "object", "properties": props, "required": req, "additionalProperties": false}
	}
	if c.Sandbox.FileTools && (a.saf != nil || fileBrokerAvailable()) {
		d = append(d, Obj{"name": "workspace_read", "description": "Read a regular workspace-relative file up to 64 KiB; requires approval", "inputSchema": schema(Obj{"path": Obj{"type": "string"}}, []any{"path"})}, Obj{"name": "workspace_create", "description": "Create a new file, never overwrite, within workspace; requires approval", "inputSchema": schema(Obj{"path": Obj{"type": "string"}, "content": Obj{"type": "string"}}, []any{"path", "content"})})
	}
	if c.Sandbox.NetworkTools {
		d = append(d, Obj{"name": "sandbox_https_get", "description": "HTTPS GET on explicit configured public host, no redirects or query; requires approval", "inputSchema": schema(Obj{"url": Obj{"type": "string"}}, []any{"url"})})
	}
	return d
}
func isSandboxBuiltin(name string) bool {
	return name == programTool || name == "workspace_read" || name == "workspace_create" || name == "sandbox_https_get"
}
func (a *App) invokeSandbox(ctx context.Context, s *Session, c Config, name string, args Obj, channel string) (string, error) {
	if (channel != "gui" && channel != "model") || !sessionToolAllowed(c, s, name) {
		return "", policyError("POLICY_DENIED", "tool not authorized for this session/origin")
	}
	var def Obj
	for _, d := range a.extraToolDefs(c) {
		if d["name"] == name {
			def = d
			break
		}
	}
	if def == nil {
		return "", policyError("SANDBOX_UNAVAILABLE", "tool disabled or backend unavailable")
	}
	if name == programTool {
		return a.runProgram(ctx, s, c, args, channel)
	}
	if e := checkArgs(obj(def["inputSchema"]), args); e != nil {
		return "", policyError("REVIEW_CORRECTNESS", e.Error())
	}
	if name == "sandbox_https_get" {
		u, e := permittedURL(str(args["url"]), c.Sandbox.AllowedHosts)
		if e != nil {
			return "", policyError("POLICY_DENIED", e.Error())
		}
		if e = a.requestOnce(ctx, s, Obj{"title": name, "url": u.String(), "scope": "one GET; no redirect, credentials or query"}); e != nil {
			return "", e
		}
		if policyDigest(a.config()) != policyDigest(c) {
			return "", policyError("POLICY_DENIED", "policy changed")
		}
		return sandboxGET(ctx, u)
	}
	content := str(args["content"])
	if len(content) > 65536 {
		return "", policyError("REVIEW_CORRECTNESS", "content too large")
	}
	if a.saf != nil {
		return a.invokeSafFile(ctx, s, c, name, str(args["path"]), content, channel)
	}
	p, e := canonicalRelative(str(args["path"]))
	if e != nil {
		return "", policyError("POLICY_DENIED", e.Error())
	}
	if s == nil || s.ID == "" {
		return "", policyError("POLICY_DENIED", "session required")
	}
	if protectedCorePath(s.Cwd, p, a.dir) {
		return "", policyError("POLICY_DENIED", "core private path")
	}
	if e = validateWorkspaceRoot(s.Cwd); e != nil {
		return "", e
	}
	rootID, e := workspaceRootID(s.Cwd)
	if e != nil {
		return "", policyError("SANDBOX_UNAVAILABLE", e.Error())
	}
	grantID, e := a.requestPath(ctx, s, c, name, p, channel, rootID, content)
	if e != nil {
		return "", e
	}
	a.mu.Lock()
	defer a.mu.Unlock() // short bounded regular-file operation, serialize with config/revocation
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if policyDigest(a.cfg) != policyDigest(c) {
		return "", policyError("POLICY_DENIED", "policy changed")
	}
	if grantID != "" && !pathMatches(a.grants[grantID], s, a.cfg, name, p, channel, rootID, time.Now()) {
		return "", policyError("POLICY_DENIED", "grant expired or revoked")
	}
	return sandboxFile(s.Cwd, rootID, p, name, content)
}
func (a *App) requestOnce(ctx context.Context, s *Session, detail Obj) error {
	if s == nil || s.ID == "" {
		return policyError("REVIEW_NEEDS_USER", "session required")
	}
	a.mu.Lock()
	interactive := a.origin != ""
	a.mu.Unlock()
	if !interactive {
		return policyError("REVIEW_NEEDS_USER", "headless network call requires human approval")
	}
	p := &Permission{ID: uid(), Session: s.ID, Request: Obj{"kind": "local_tool", "toolCall": detail, "options": []any{Obj{"optionId": "once", "name": "允许一次"}, Obj{"optionId": "deny", "name": "拒绝"}}}, answer: make(chan string, 1)}
	a.mu.Lock()
	a.permissions[p.ID] = p
	a.signal()
	a.mu.Unlock()
	defer func() { a.mu.Lock(); delete(a.permissions, p.ID); a.signal(); a.mu.Unlock() }()
	t := time.NewTimer(2 * time.Minute)
	defer t.Stop()
	select {
	case answer := <-p.answer:
		if answer == "once" && ctx.Err() == nil {
			return nil
		}
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
	}
	return policyError("POLICY_DENIED", "not approved")
}
func grantCoversPath(g PathGrant, p string) bool {
	if g.Path == p {
		return true
	}
	return g.Recursive && strings.HasPrefix(p, g.Path+"/")
}
func grantParent(p string) string { return path.Dir(p) }
