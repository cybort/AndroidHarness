package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

type fakeEmbeddedFiles struct {
	token   string
	write   bool
	open    int
	key     string
	prepare func()
}

func (b *fakeEmbeddedFiles) binding(_ context.Context, key string) (string, bool, error) {
	b.key = key
	return b.token, b.write, nil
}

func (b *fakeEmbeddedFiles) file(_ context.Context, key, token, op, p, content string, check func() error) (string, error) {
	if b.prepare != nil {
		b.prepare()
	}
	if err := check(); err != nil {
		return "", err
	}
	b.open++
	return "measured file contents", nil
}

func TestSAFPathAndWorkspaceBoundary(t *testing.T) {
	for _, p := range []string{"../file", "a/../file", "./file", "foo//bar", "/file", "a/.git/config", "content://file", "a/credentials", "a/file/"} {
		if _, err := safPath(p); err == nil {
			t.Errorf("accepted invalid document path %q", p)
		}
	}
	if got, err := safPath("目录/テスト.txt"); err != nil || got != "目录/テスト.txt" {
		t.Fatalf("valid exact name was not preserved: %q %v", got, err)
	}
	w := Workspace{ID: "alpha", Root: "/data"}
	c := Config{Workspaces: []Workspace{w}}
	s := &Session{Cwd: "/data", Profile: &SessionProfile{Workspace: w}}
	if got, ok := safWorkspace(c, s); !ok || got != w {
		t.Fatalf("registered workspace unavailable: %+v", got)
	}
	other := Workspace{ID: "beta", Root: w.Root}
	if safWorkspaceKey(other) == safWorkspaceKey(w) {
		t.Fatal("two workspaces with the same CWD must not share a binding")
	}
	s.Profile.Workspace = other
	if _, ok := safWorkspace(c, s); ok {
		t.Fatal("unregistered workspace inherited a grant")
	}
	s.Profile.Workspace = w
	s.Cwd = "/other"
	if _, ok := safWorkspace(c, s); ok {
		t.Fatal("moved session inherited a grant")
	}
}

func TestSAFGrantTokenAndBeforeOpenRevalidation(t *testing.T) {
	w := Workspace{ID: "alpha", Root: "/data"}
	c := Config{Workspaces: []Workspace{w}}
	s := &Session{ID: "session", Cwd: w.Root, Profile: &SessionProfile{Workspace: w, Identity: Identity{ID: "default"}}}
	b := &fakeEmbeddedFiles{token: "selection-1"}
	a := &App{cfg: c, saf: b, grants: map[string]PathGrant{}}
	g := PathGrant{ID: "permission", Workspace: w.ID, Identity: "default", Root: w.Root, RootID: "saf:" + b.token, Path: "file", Operation: "workspace_read", Tool: "workspace_read", Channel: "gui", Scope: "path", Expires: time.Now().Add(time.Hour), PolicyDigest: policyDigest(c)}
	a.grants[g.ID] = g
	ctx := context.Background()
	got, err := a.invokeSafFile(ctx, s, c, "workspace_read", "file", "", "gui")
	if err != nil || got != "measured file contents" || b.open != 1 || b.key != safWorkspaceKey(w) {
		t.Fatalf("correct approval didn't reach SAF backend: %q, %v", got, err)
	}
	b.token = "selection-2"
	_, err = a.invokeSafFile(ctx, s, c, "workspace_read", "file", "", "gui")
	if err == nil || !strings.Contains(err.Error(), "REVIEW_NEEDS_USER") || b.open != 1 {
		t.Fatalf("approval survived tree reselection: %v; opens=%d", err, b.open)
	}
	b.token = "selection-1"
	b.prepare = func() { a.mu.Lock(); delete(a.grants, g.ID); a.mu.Unlock() }
	_, err = a.invokeSafFile(ctx, s, c, "workspace_read", "file", "", "gui")
	if err == nil || !strings.Contains(err.Error(), "revoked") || b.open != 1 {
		t.Fatalf("revocation before descriptor use did not take effect: %v; opens=%d", err, b.open)
	}
	_, err = a.invokeSafFile(ctx, s, c, "workspace_create", "file", "new bytes", "gui")
	if err == nil || !strings.Contains(err.Error(), "writable") {
		t.Fatalf("read-only SAF selection allowed a write: %v", err)
	}
}
