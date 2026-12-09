package main

import (
	"context"
	"os"
	"path/filepath"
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
	w := Workspace{ID: "alpha", Root: safTestRoot(t)}
	c := Config{Workspaces: []Workspace{w}}
	s := &Session{Cwd: w.Root, Profile: &SessionProfile{Workspace: w}}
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
	s.Cwd = safTestRoot(t)
	if _, ok := safWorkspace(c, s); ok {
		t.Fatal("moved session inherited a grant")
	}
}

func safTestRoot(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestSAFWorkspaceRegisteredSpelling(t *testing.T) {
	root := safTestRoot(t)
	t.Run("trailing separator", func(t *testing.T) {
		w := Workspace{ID: "alpha", Root: root + string(filepath.Separator)}
		c := Config{Workspaces: []Workspace{w}}
		profile, cwd, _, err := resolveSessionProfile(c, "", w.ID, "", "", "")
		if err != nil {
			t.Fatal(err)
		}
		s := &Session{Cwd: cwd, Profile: profile}
		got, ok := safWorkspace(c, s)
		if !ok || got != w || safWorkspaceKey(got) != safWorkspaceKey(w) {
			t.Fatalf("expected original binding for canonical session, got %+v, %v", got, ok)
		}
		c.Workspaces[0].Root = safTestRoot(t)
		if _, ok := safWorkspace(c, s); ok {
			t.Fatal("accepted a different resolved root")
		}
	})
	t.Run("symlink then retarget", func(t *testing.T) {
		alias := filepath.Join(safTestRoot(t), "alias")
		if err := os.Symlink(root, alias); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		w := Workspace{ID: "alpha", Root: alias}
		c := Config{Workspaces: []Workspace{w}}
		profile, cwd, _, err := resolveSessionProfile(c, "", w.ID, "", "", "")
		if err != nil {
			t.Fatal(err)
		}
		s := &Session{Cwd: cwd, Profile: profile}
		if got, ok := safWorkspace(c, s); !ok || got != w {
			t.Fatalf("expected original alias binding, got %+v, %v", got, ok)
		}
		if err := os.Remove(alias); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(safTestRoot(t), alias); err != nil {
			t.Fatal(err)
		}
		if _, ok := safWorkspace(c, s); ok {
			t.Fatal("accepted a retargeted alias")
		}
	})
}

func TestSAFGrantTokenAndBeforeOpenRevalidation(t *testing.T) {
	w := Workspace{ID: "alpha", Root: safTestRoot(t)}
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

func TestSAFWorkspaceRevalidatesAliasAfterApproval(t *testing.T) {
	root, replacement := safTestRoot(t), safTestRoot(t)
	alias := filepath.Join(safTestRoot(t), "workspace")
	if err := os.Symlink(root, alias); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	w := Workspace{ID: "alpha", Root: alias}
	c := Config{Workspaces: []Workspace{w}}
	profile, cwd, _, err := resolveSessionProfile(c, "", w.ID, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	s := &Session{ID: "session", Cwd: cwd, Profile: profile}
	b := &fakeEmbeddedFiles{token: "selection-1"}
	g := PathGrant{ID: "grant", Workspace: w.ID, Identity: "default", Root: cwd, RootID: "saf:" + b.token, Path: "file", Operation: "workspace_read", Tool: "workspace_read", Channel: "gui", Scope: "path", Expires: time.Now().Add(time.Hour), PolicyDigest: policyDigest(c)}
	a := &App{cfg: c, saf: b, grants: map[string]PathGrant{g.ID: g}}
	b.prepare = func() {
		if err := os.Remove(alias); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(replacement, alias); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.invokeSafFile(context.Background(), s, c, "workspace_read", "file", "", "gui"); err == nil || !strings.Contains(err.Error(), "workspace root changed") || b.open != 0 {
		t.Fatalf("retargeted alias reached provider I/O: %v, opens=%d", err, b.open)
	}
}
