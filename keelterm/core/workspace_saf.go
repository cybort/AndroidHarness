package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// Embedded applications can provide a separately authorized workspace backend.
// This interface does not replace the Linux descriptor broker or grant WASI
// snapshots access to Android documents.
type embeddedWorkspaceFiles interface {
	binding(context.Context, string) (string, bool, error)
	file(context.Context, string, string, string, string, string, func() error) (string, error)
}

// Tie the association to the registered workspace ID and configured root. Never
// resolve arbitrary browser/session CWDs or accept a document URI from a tool.
func safWorkspaceKey(w Workspace) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(w.ID+"\x00"+w.Root)))
}

func safWorkspace(c Config, s *Session) (Workspace, bool) {
	if s == nil || s.Profile == nil || s.Profile.Workspace.ID == "" {
		return Workspace{}, false
	}
	saved := s.Profile.Workspace
	if saved.Root != s.Cwd {
		return Workspace{}, false
	}
	for _, w := range c.Workspaces {
		if w.ID != saved.ID || !filepath.IsAbs(w.Root) {
			continue
		}
		// Session setup resolves the root, but the Android picker keys its
		// binding by the original registry row. Canonicalize only for
		// comparison, and return the unmodified row.
		if root, err := filepath.EvalSymlinks(filepath.Clean(w.Root)); err == nil && root == saved.Root {
			return w, true
		}
		return Workspace{}, false
	}
	return Workspace{}, false
}

func safPath(raw string) (string, error) {
	p, err := canonicalRelative(raw)
	if err != nil {
		return "", err
	}
	// Android names are exact. Do not collapse dot segments or repeated slashes
	// before displaying/authorizing the selected document name.
	if p != raw || strings.Count(p, "/") >= 128 {
		return "", policyError("POLICY_DENIED", "invalid document path")
	}
	return p, nil
}

func (a *App) invokeSafFile(ctx context.Context, s *Session, c Config, name, raw, content, channel string) (string, error) {
	p, err := safPath(raw)
	if err != nil {
		return "", policyError("POLICY_DENIED", err.Error())
	}
	w, ok := safWorkspace(c, s)
	if !ok {
		return "", policyError("POLICY_DENIED", "select a registered SAF workspace")
	}
	key := safWorkspaceKey(w)
	token, writable, err := a.saf.binding(ctx, key)
	if err != nil || token == "" {
		return "", policyError("SANDBOX_UNAVAILABLE", "folder not bound or Android grant revoked")
	}
	if name == "workspace_create" && !writable {
		return "", policyError("POLICY_DENIED", "folder does not have a writable Android grant")
	}
	// A replacement selection always has a new token, even for the same tree.
	rootID := "saf:" + token
	grantID, err := a.requestPath(ctx, s, c, name, p, channel, rootID, content)
	if err != nil {
		return "", err
	}
	revalidate := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Do not hold the core mutex while resolving a local path. If a
		// symlink was retargeted while approval was pending, deny the call.
		if _, ok := safWorkspace(c, s); !ok {
			return policyError("POLICY_DENIED", "workspace root changed")
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if policyDigest(a.cfg) != policyDigest(c) {
			return policyError("POLICY_DENIED", "policy changed")
		}
		if grantID != "" && !pathMatches(a.grants[grantID], s, a.cfg, name, p, channel, rootID, time.Now()) {
			return policyError("POLICY_DENIED", "grant expired or revoked")
		}
		return nil
	}
	if err := revalidate(); err != nil {
		return "", err
	}
	return a.saf.file(ctx, key, token, name, p, content, revalidate)
}
