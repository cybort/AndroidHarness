package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Policy v1 is deliberately small. Native host execution is a separately
// declared trust boundary. No file/network restriction is claimed for it.
type SandboxPolicy struct {
	ProgrammaticToolCalling bool         `json:"programmaticToolCalling,omitempty"`
	ReviewRules             []reviewRule `json:"reviewRules,omitempty"`
	ShadowReview            bool         `json:"shadowReview,omitempty"`
	TrustedNative           bool         `json:"trustedNative"`
	TrustedPeers            bool         `json:"trustedPeers"`
	AllowRemoteMCP          bool         `json:"allowRemoteMcp"`
	FileTools               bool         `json:"fileTools"`
	NetworkTools            bool         `json:"networkTools"`
	AllowedHosts            []string     `json:"allowedHosts,omitempty"`
}
type PathGrant struct {
	ID           string    `json:"id"`
	Session      string    `json:"session,omitempty"`
	Workspace    string    `json:"workspace"`
	Identity     string    `json:"identity"`
	Root         string    `json:"root"`
	Path         string    `json:"path"`
	RootID       string    `json:"rootId"`
	Recursive    bool      `json:"recursive"`
	Operation    string    `json:"operation"`
	Scope        string    `json:"scope"`
	Expires      time.Time `json:"expires"`
	PolicyDigest string    `json:"policyDigest"`
	Tool         string    `json:"tool"`
	Channel      string    `json:"channel"`
}

func policyDigest(c Config) string {
	b, _ := json.Marshal(c)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}
func policyError(code, msg string) error { return fmt.Errorf("%s: executed=false; %s", code, msg) }
func policyAllow(c Config, t Tool, channel string) error {
	if t.backend() == "native" && !c.Sandbox.TrustedNative {
		return policyError("SANDBOX_UNAVAILABLE", "native host execution is disabled; register a WASI tool or explicitly enable trusted native execution")
	}
	return nil
}
func canonicalRelative(p string) (string, error) {
	if p == "" || len(p) > 4096 || filepath.IsAbs(p) || strings.ContainsAny(p, "\\:\x00") || !filepath.IsLocal(p) {
		return "", errors.New("invalid workspace-relative path")
	}
	p = filepath.ToSlash(filepath.Clean(p))
	if p == "." || p == ".." || strings.HasPrefix(p, "../") {
		return "", errors.New("invalid path")
	}
	for _, part := range strings.Split(p, "/") {
		n := strings.ToLower(part)
		if strings.HasPrefix(n, ".") || n == "credentials" || n == "secrets" || n == "id_rsa" || n == "id_ed25519" {
			return "", errors.New("protected path")
		}
	}
	return p, nil
}
func workspaceIdentity(s *Session) (string, string) {
	if s.Profile != nil {
		return s.Profile.Workspace.ID, s.Profile.Identity.ID
	}
	return "", "default"
}
func pathMatches(g PathGrant, s *Session, c Config, op, path, channel, rootID string, now time.Time) bool {
	ws, id := workspaceIdentity(s)
	if g.PolicyDigest != policyDigest(c) || g.Identity != id || g.Workspace != ws || g.Root != s.Cwd || g.RootID != rootID || g.Operation != op || g.Tool != op || g.Channel != channel || !now.Before(g.Expires) {
		return false
	}
	if g.Scope == "session" {
		return g.Session == s.ID
	}
	if g.Scope == "path" {
		return grantCoversPath(g, path)
	}
	return false
}
func (a *App) matchingGrant(s *Session, c Config, op, path, channel, rootID string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	for id, g := range a.grants {
		if pathMatches(g, s, c, op, path, channel, rootID, time.Now()) {
			return id
		}
	}
	return ""
}
func (a *App) grantList() []PathGrant {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []PathGrant{}
	for _, g := range a.grants {
		if time.Now().Before(g.Expires) && g.PolicyDigest == policyDigest(a.cfg) {
			out = append(out, g)
		}
	}
	return out
}
func (a *App) revokeGrant(id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	g, ok := a.grants[id]
	delete(a.grants, id)
	if e := a.persistGrantsLocked(); e != nil {
		if ok {
			a.grants[id] = g
		}
		return e
	}
	if ok {
		for sid, s := range a.sessions {
			ws, id := workspaceIdentity(s)
			if (g.Scope == "session" && sid == g.Session) || (g.Scope == "path" && ws == g.Workspace && id == g.Identity && s.Cwd == g.Root) {
				if cancel := a.running[sid]; cancel != nil {
					cancel()
				}
			}
		}
	}
	a.signal()
	return nil
}

// Empty grant ID means a fresh single-use human approval bound to this call.
// A reusable rule is revalidated under the execution lock, so revocation cannot
// race a subsequent file access. Approval requests never carry raw file content.
func (a *App) requestPath(ctx context.Context, s *Session, c Config, op, path, channel, rootID, content string) (string, error) {
	if channel == "mcp" || s == nil || s.ID == "" {
		return "", policyError("REVIEW_NEEDS_USER", "headless file calls are not authorized")
	}
	if id := a.matchingGrant(s, c, op, path, channel, rootID); id != "" {
		return id, nil
	}
	a.mu.Lock()
	interactive := a.origin != ""
	a.mu.Unlock()
	if !interactive {
		return "", policyError("REVIEW_NEEDS_USER", "headless request has no matching grant")
	}
	opts := []any{Obj{"optionId": "once", "name": "允许一次"}, Obj{"optionId": "session", "name": "本会话允许 · 相同操作/工作区"}, Obj{"optionId": "deny", "name": "拒绝"}}
	ws, _ := workspaceIdentity(s)
	if ws != "" {
		opts = append(opts, Obj{"optionId": "path", "name": "本路径允许 · 精确文件 / 7 天"})
		if grantParent(path) != "." {
			opts = append(opts, Obj{"optionId": "path_dir", "name": "本目录允许（含子目录）: " + grantParent(path)})
		}
	}
	detail := Obj{"title": op, "path": path, "workspace": s.Cwd, "channel": channel, "scope": "session: same operation across workspace; path: exact file or explicitly shown subtree, 7 days", "rootId": rootID}
	if strings.HasPrefix(rootID, "saf:") {
		detail["workspace"] = ws + " (Android folder)"
	}
	if op == "workspace_create" {
		detail["bytes"] = len(content)
		detail["sha256"] = fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
	}
	p := &Permission{ID: uid(), Session: s.ID, Request: Obj{"kind": "local_tool", "toolCall": detail, "options": opts}, answer: make(chan string, 1)}
	a.mu.Lock()
	a.permissions[p.ID] = p
	a.signal()
	a.mu.Unlock()
	defer func() { a.mu.Lock(); delete(a.permissions, p.ID); a.signal(); a.mu.Unlock() }()
	if c.Sandbox.ShadowReview {
		reviewCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		go a.reviewPending(reviewCtx, p, c, op, len(content))
	}
	timer := time.NewTimer(2 * time.Minute)
	defer timer.Stop()
	var answer string
	select {
	case answer = <-p.answer:
	case <-ctx.Done():
		return "", ctx.Err()
	case <-timer.C:
		return "", policyError("REVIEW_NEEDS_USER", "approval timed out")
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if answer != "once" && answer != "session" && answer != "path" && answer != "path_dir" {
		return "", policyError("POLICY_DENIED", "user did not approve")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if policyDigest(a.cfg) != policyDigest(c) {
		return "", policyError("POLICY_DENIED", "policy changed; request fresh approval")
	}
	if answer == "once" {
		return "", nil
	}
	ws, id := workspaceIdentity(s)
	if (answer == "path" || answer == "path_dir") && ws == "" {
		return "", policyError("POLICY_DENIED", "register a workspace before cross-session path approval")
	}
	recursive := answer == "path_dir"
	if recursive {
		path = grantParent(path)
		answer = "path"
	}
	g := PathGrant{ID: uid(), Session: s.ID, Workspace: ws, Identity: id, Root: s.Cwd, RootID: rootID, Path: path, Recursive: recursive, Operation: op, Scope: answer, Expires: time.Now().Add(7 * 24 * time.Hour), PolicyDigest: policyDigest(c), Tool: op, Channel: channel}
	a.grants[g.ID] = g
	if e := a.persistGrantsLocked(); e != nil {
		delete(a.grants, g.ID)
		return "", e
	}
	a.signal()
	return g.ID, nil
}

// Do not let the tool broker enter its own private data directory even when
// the user accidentally selects an ancestor as the workspace.
func protectedCorePath(root, path, private string) bool {
	resolved, e := filepath.EvalSymlinks(private)
	if e != nil {
		return true
	}
	private = resolved
	target := filepath.Join(root, filepath.FromSlash(path))
	rel, e := filepath.Rel(private, target)
	if e != nil {
		return true
	}
	return rel == "." || filepath.IsLocal(rel)
}
func validateWorkspaceRoot(root string) error {
	p, e := filepath.EvalSymlinks(root)
	if e != nil || p != root {
		return errors.New("workspace root changed or unavailable")
	}
	i, e := os.Stat(root)
	if e != nil || !i.IsDir() {
		return errors.New("workspace root unavailable")
	}
	return nil
}

func (a *App) persistGrantsLocked() error {
	out := map[string]PathGrant{}
	for k, g := range a.grants {
		if g.Scope == "path" && time.Now().Before(g.Expires) {
			out[k] = g
		}
	}
	return writeJSON(filepath.Join(a.dir, "path-grants.json"), out)
}
func (a *App) loadGrants() error {
	b, e := os.ReadFile(filepath.Join(a.dir, "path-grants.json"))
	if errors.Is(e, os.ErrNotExist) {
		return nil
	}
	if e != nil {
		return e
	}
	if e = json.Unmarshal(b, &a.grants); e != nil {
		return e
	}
	if a.grants == nil {
		a.grants = map[string]PathGrant{}
	}
	return nil
}
