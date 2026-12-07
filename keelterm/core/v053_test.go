package main

import (
	"context"
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestIdentityWorkspaceSnapshotAndFork(t *testing.T) {
	a := appTest(t)
	root := t.TempDir()
	c := a.config()
	c.Identities = []Identity{{ID: "engineer", Name: "Engineer", Revision: 1, Instructions: "version one", Skills: []string{"review"}}, {ID: "research", Name: "Researcher", Revision: 1, Instructions: "research"}}
	c.Workspaces = []Workspace{{ID: "project", Name: "Project", Root: root, Instructions: "project rules", DefaultIdentity: "engineer"}}
	if e := a.saveConfig(c); e != nil {
		t.Fatal(e)
	}
	s, e := a.createProfile("", "", "first", []string{"extra"}, "", "project", "task-specific")
	if e != nil {
		t.Fatal(e)
	}
	if s.Profile.Identity.ID != "engineer" || s.Profile.Identity.Revision != 1 || s.Cwd != root || !strings.Contains(sessionInstructions(s, a.config()), "task-specific") || len(s.Skills) != 2 {
		t.Fatalf("bad profile %+v", s)
	}
	a.addMessages(s.ID, Obj{"role": "user", "content": "first task"})
	c = a.config()
	c.Identities[0].Instructions = "version two"
	if e = a.saveConfig(c); e != nil {
		t.Fatal(e)
	}
	old, _ := a.get(s.ID)
	if old.Profile.Identity.Instructions != "version one" {
		t.Fatal("snapshot mutated")
	}
	fresh, e := a.createProfile("", "", "second", nil, "", "project", "")
	if e != nil || fresh.Profile.Identity.Revision != 2 || len(fresh.Messages) != 0 {
		t.Fatal(fresh, e)
	}
	fork, e := a.forkSession(s.ID, "research")
	if e != nil || fork.ParentSessionID != s.ID || len(fork.Messages) != 1 || fork.Profile.Identity.ID != "research" || fork.Profile.Instructions != "task-specific" {
		t.Fatal(fork, e)
	}
	a.addMessages(fork.ID, Obj{"role": "user", "content": "fork only"})
	old, _ = a.get(s.ID)
	if len(old.Messages) != 1 {
		t.Fatal("fork mutated parent")
	}
	switched, e := a.takeoverSession(s.ID, "research")
	if e != nil || switched.Profile.Identity.ID != "research" || len(switched.Messages) != 1 {
		t.Fatal(switched, e)
	}
	b, e := newApp(a.dir, "sessions.json")
	if e != nil {
		t.Fatal(e)
	}
	persisted, e := b.get(s.ID)
	if e != nil || persisted.Profile.Identity.ID != "research" {
		t.Fatal(persisted, e)
	}
}
func TestLiveIdentityRestrictions(t *testing.T) {
	a := appTest(t)
	c := a.config()
	allow := []string{"platform_info"}
	c.Identities = []Identity{{ID: "limited", Name: "Limited", Revision: 1, AllowedTools: &allow}}
	if e := a.saveConfig(c); e != nil {
		t.Fatal(e)
	}
	s, e := a.createProfile(t.TempDir(), "local", "restricted", nil, "limited", "", "")
	if e != nil {
		t.Fatal(e)
	}
	if !sessionToolAllowed(a.config(), s, "platform_info") || sessionToolAllowed(a.config(), s, "workspace_read") {
		t.Fatal("identity filter failed")
	}
	c = a.config()
	empty := []string{}
	c.Identities[0].AllowedTools = &empty
	if e = a.saveConfig(c); e != nil {
		t.Fatal(e)
	}
	if sessionToolAllowed(a.config(), s, "platform_info") {
		t.Fatal("live revoke ignored")
	}
}
func TestPolicyDefaultDenyNative(t *testing.T) {
	a := appTest(t)
	c := a.config()
	c.Tools = []Tool{{Name: "native", Command: "echo", Args: []string{"ok"}, Enabled: true, AllowModel: true, Expose: true, Schema: Obj{"type": "object"}}}
	if e := a.saveConfig(c); e != nil {
		t.Fatal(e)
	}
	for _, channel := range []string{"gui", "model", "mcp"} {
		if _, e := execTool(context.Background(), a.config(), "native", Obj{}, a.dir, channel); e == nil || !strings.Contains(e.Error(), "SANDBOX_UNAVAILABLE") {
			t.Fatal(channel, e)
		}
	}
	if len(toolDefs(a.config(), "model")) != 1 || len(toolDefs(a.config(), "mcp")) != 1 {
		t.Fatal("blocked tool advertised")
	}
}
func TestShellLiteralJudge(t *testing.T) {
	if !wasmAvailable() {
		t.Skip("parser requires full build")
	}
	allow := [][]string{{"echo", "hello world"}, {"true"}, {"printf", "x"}}
	for _, s := range []string{"echo 'hello world' && true", "printf x | true", "true; true"} {
		if e := judgeShell(s, allow); e != nil {
			t.Fatalf("%q: %v", s, e)
		}
	}
	for _, s := range []string{"echo $(true)", "echo $HOME", "true > out", "true &", "true || eval true", "printf *", "X=1 true", "for x in a; do true; done", "true; false", "echo $'hello world'", "true\nsource x"} {
		if e := judgeShell(s, allow); e == nil {
			t.Fatalf("accepted dynamic shell %q", s)
		}
	}
	if e := commandJudge(Tool{Command: "powershell.exe"}, []string{"-Command", "echo x"}); e == nil {
		t.Fatal("unsupported dialect accepted")
	}
}
func TestNetworkPolicy(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "10.0.0.1", "169.254.169.254", "100.64.0.1", "::1", "::ffff:127.0.0.1", "fe80::1", "fc00::1", "64:ff9b::a00:1", "192.0.2.1"} {
		if publicIP(netip.MustParseAddr(ip)) {
			t.Fatal("allowed", ip)
		}
	}
	for _, ip := range []string{"8.8.8.8", "2606:4700:4700::1111"} {
		if !publicIP(netip.MustParseAddr(ip)) {
			t.Fatal("blocked public", ip)
		}
	}
	hosts := []string{"example.com"}
	if _, e := permittedURL("https://example.com/docs", hosts); e != nil {
		t.Fatal(e)
	}
	for _, u := range []string{"http://example.com", "https://evil.example.com", "https://example.com:444/", "https://u@example.com/", "https://example.com/?secret=x", "https://127.0.0.1/", "https://example.com./"} {
		if _, e := permittedURL(u, hosts); e == nil {
			t.Fatal("allowed", u)
		}
	}
}
func pendingApproval(t *testing.T, a *App, option string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		p := a.permissionList()
		if len(p) > 0 {
			if e := a.answerPermission(str(p[0]["id"]), option); e != nil {
				t.Fatal(e)
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("approval not requested")
}
func TestFileGrantPersistenceAndRevocation(t *testing.T) {
	if !fileBrokerAvailable() {
		t.Skip("openat2 unavailable")
	}
	a := appTest(t)
	root := t.TempDir()
	os.Mkdir(filepath.Join(root, "docs"), 0700)
	os.WriteFile(filepath.Join(root, "docs", "a.txt"), []byte("hello"), 0600)
	os.WriteFile(filepath.Join(root, "docs", "b.txt"), []byte("world"), 0600)
	c := a.config()
	c.Sandbox.FileTools = true
	c.Workspaces = []Workspace{{ID: "project", Name: "Project", Root: root}}
	if e := a.saveConfig(c); e != nil {
		t.Fatal(e)
	}
	s, e := a.createProfile("", "local", "file", nil, "", "project", "")
	if e != nil {
		t.Fatal(e)
	}
	a.origin = "http://127.0.0.1:8765"
	c = a.config()
	type result struct {
		out string
		e   error
	}
	done := make(chan result, 1)
	go func() {
		o, e := a.invokeSandbox(context.Background(), s, c, "workspace_read", Obj{"path": "docs/a.txt"}, "model")
		done <- result{o, e}
	}()
	pendingApproval(t, a, "path")
	r := <-done
	if r.e != nil || r.out != "hello" {
		t.Fatal(r)
	}
	g := a.grantList()
	if len(g) != 1 || g[0].Scope != "path" || g[0].Recursive {
		t.Fatal(g)
	}
	next, e := a.createProfile("", "local", "next", nil, "", "project", "")
	if e != nil {
		t.Fatal(e)
	}
	o, e := a.invokeSandbox(context.Background(), next, c, "workspace_read", Obj{"path": "docs/a.txt"}, "model")
	if e != nil || o != "hello" {
		t.Fatal(o, e)
	}
	b, e := newApp(a.dir, "sessions.json")
	if e != nil {
		t.Fatal(e)
	}
	o, e = b.invokeSandbox(context.Background(), next, b.config(), "workspace_read", Obj{"path": "docs/a.txt"}, "model")
	if e != nil || o != "hello" {
		t.Fatal(o, e)
	}
	if _, e = b.invokeSandbox(context.Background(), next, b.config(), "workspace_read", Obj{"path": "docs/b.txt"}, "model"); e == nil {
		t.Fatal("path widened")
	}
	if _, e = b.invokeSandbox(context.Background(), next, b.config(), "workspace_create", Obj{"path": "docs/a.txt", "content": "bad"}, "model"); e == nil {
		t.Fatal("operation widened")
	}
	if e = b.revokeGrant(g[0].ID); e != nil {
		t.Fatal(e)
	}
	if _, e = b.invokeSandbox(context.Background(), next, b.config(), "workspace_read", Obj{"path": "docs/a.txt"}, "model"); e == nil {
		t.Fatal("revoke failed")
	}
}
func TestFileBrokerEscapeAndCreate(t *testing.T) {
	if !fileBrokerAvailable() {
		t.Skip("openat2 unavailable")
	}
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret")
	os.WriteFile(outside, []byte("secret"), 0600)
	os.Symlink(outside, filepath.Join(root, "alias"))
	os.Link(outside, filepath.Join(root, "hard"))
	id, e := workspaceRootID(root)
	if e != nil {
		t.Fatal(e)
	}
	for _, p := range []string{"alias", "hard", "../secret"} {
		if _, e = sandboxFile(root, id, p, "workspace_read", ""); e == nil {
			t.Fatal("escape accepted", p)
		}
	}
	for _, p := range []string{"../outside", ".env", "a/.git/config", "/etc/passwd", "a\\b", "C:foo"} {
		if _, e = canonicalRelative(p); e == nil {
			t.Fatal("bad path accepted", p)
		}
	}
	if _, e = sandboxFile(root, id, "created.txt", "workspace_create", "ok"); e != nil {
		t.Fatal(e)
	}
	if _, e = sandboxFile(root, id, "created.txt", "workspace_create", "replace"); e == nil {
		t.Fatal("overwrote existing")
	}
	if _, e = sandboxFile(root, "wrong-id", "created.txt", "workspace_read", ""); e == nil {
		t.Fatal("root replacement accepted")
	}
}
func TestGrantScopeAndPolicyRevision(t *testing.T) {
	a := appTest(t)
	c := a.config()
	s, e := a.create(t.TempDir(), "local", "scope", nil)
	if e != nil {
		t.Fatal(e)
	}
	g := PathGrant{ID: "g", Session: s.ID, Root: s.Cwd, RootID: "id", Identity: "default", Operation: "workspace_read", Tool: "workspace_read", Channel: "model", Scope: "path", Path: "docs", Recursive: true, Expires: time.Now().Add(time.Hour), PolicyDigest: policyDigest(c)}
	if !pathMatches(g, s, c, "workspace_read", "docs/a", "model", "id", time.Now()) || pathMatches(g, s, c, "workspace_read", "docs-other/a", "model", "id", time.Now()) || pathMatches(g, s, c, "workspace_read", "docs/a", "gui", "id", time.Now()) {
		t.Fatal("scope wrong")
	}
	c.Sandbox.FileTools = true
	if e = a.saveConfig(c); e != nil {
		t.Fatal(e)
	}
	c = a.config()
	c.Sandbox.FileTools = false
	if e = a.saveConfig(c); e != nil {
		t.Fatal(e)
	}
	if pathMatches(g, s, a.config(), "workspace_read", "docs/a", "model", "id", time.Now()) {
		t.Fatal("reverted policy resurrected grant")
	}
}
func TestWASISnapshotRealGuest(t *testing.T) {
	if !wasmAvailable() {
		t.Skip("full WASI build required")
	}
	fixture := os.Getenv("KEEL_SNAPSHOT_FIXTURE")
	if fixture == "" {
		t.Skip("set KEEL_SNAPSHOT_FIXTURE to compiled example")
	}
	b, e := os.ReadFile(fixture)
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.WithValue(context.Background(), snapshotKey{}, map[string][]byte{"docs/input.txt": []byte("fixture")})
	out := &capped{n: 65536}
	errout := &capped{n: 65536}
	e = runWASM(ctx, b, 1024, []string{"guest"}, nil, out, errout)
	if e != nil || !strings.Contains(out.String(), "SNAPSHOT:fixture") {
		t.Fatal(out.String(), errout.String(), e)
	}
}
func TestAuditRedaction(t *testing.T) {
	a := appTest(t)
	a.auditCall("s", "workspace_create", "model", "capability-broker", Obj{"content": "secret-canary"}, a.config(), nil)
	b, e := os.ReadFile(filepath.Join(a.dir, "sandbox-audit-sessions.json"))
	if e != nil || strings.Contains(string(b), "secret-canary") {
		t.Fatal(string(b), e)
	}
	var log []SandboxAudit
	if e = json.Unmarshal(b, &log); e != nil || len(log) != 1 || log[0].RequestDigest == "" {
		t.Fatal(log, e)
	}
}
func TestLinuxBwrapIsolation(t *testing.T) {
	if !linuxSandboxAvailable() {
		if os.Getenv("KEEL_REQUIRE_BWRAP") == "1" {
			t.Fatal("bubblewrap unavailable")
		}
		t.Skip("bubblewrap unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	t.Setenv("KEEL_SECRET_CANARY", "secret")
	tool := Tool{Command: "/usr/bin/python3", Backend: "linux-bwrap"}
	out, e := executeLinuxSandbox(ctx, tool, []string{"-c", `import os,socket; assert 'KEEL_SECRET_CANARY' not in os.environ; assert not os.path.exists('/etc/passwd'); assert not os.path.exists('/home'); print('isolated')`})
	if e != nil || !strings.Contains(out, "isolated") {
		t.Fatal(out, e)
	}
}

func TestGlobalTrustedNativeRestoresLegacyShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	a := appTest(t)
	c := a.config()
	c.Tools = []Tool{{Name: "legacy_shell", Command: "sh", Args: []string{"-c", "printf '%s' \"$(printf legacy)\""}, Enabled: true, AllowModel: true, Expose: true, Schema: Obj{"type": "object"}}}
	if e := a.saveConfig(c); e != nil {
		t.Fatal(e)
	}
	if _, e := execTool(context.Background(), a.config(), "legacy_shell", Obj{}, a.dir, "model"); e == nil {
		t.Fatal("disabled native executed")
	}
	c = a.config()
	c.Sandbox.TrustedNative = true
	if e := a.saveConfig(c); e != nil {
		t.Fatal(e)
	}
	out, e := execTool(context.Background(), a.config(), "legacy_shell", Obj{}, a.dir, "model")
	if e != nil || out != "legacy" {
		t.Fatal(out, e)
	}
	c = a.config()
	c.Tools[0].AllowModel = false
	if e := a.saveConfig(c); e != nil {
		t.Fatal(e)
	}
	if _, e := execTool(context.Background(), a.config(), "legacy_shell", Obj{}, a.dir, "model"); e == nil {
		t.Fatal("global native switch bypassed tool access flag")
	}
	c = a.config()
	c.Sandbox.TrustedNative = false
	if e := a.saveConfig(c); e != nil {
		t.Fatal(e)
	}
	if _, e := execTool(context.Background(), a.config(), "legacy_shell", Obj{}, a.dir, "mcp"); e == nil {
		t.Fatal("revoked native executed")
	}
}
