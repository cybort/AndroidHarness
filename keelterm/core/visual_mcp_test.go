package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const visualMCPFixture = `
import sys,json,os
for line in sys.stdin:
    q=json.loads(line)
    method=q.get("method")
    if "id" not in q: continue
    r={"jsonrpc":"2.0","id":q["id"]}
    if method=="server/discover":
        r["error"]={"code":-32601,"message":"legacy"}
    elif method=="initialize":
        r["result"]={"protocolVersion":"2025-11-25","capabilities":{"tools":{}}}
    elif method=="tools/list":
        r["result"]={"tools":[{"name":"browser_visual","inputSchema":{"type":"object","properties":{"canvas_protocol":{"const":1}}}},{"name":"echo","inputSchema":{"type":"object"}}]}
    elif method=="tools/call":
        r["result"]={"content":[{"type":"text","text":str(os.getpid())}]}
    else:
        r["error"]={"code":-32601,"message":"unknown"}
    print(json.dumps(r),flush=True)
`

func TestVisualMCPLeaseLifecycle(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("Python 3 fixture unavailable")
	}
	a := appTest(t)
	script := filepath.Join(a.dir, "visual-mcp.py")
	if err = os.WriteFile(script, []byte(visualMCPFixture), 0600); err != nil {
		t.Fatal(err)
	}
	c := a.config()
	c.Sandbox.TrustedPeers = true
	allowed := []string{mcpAlias("tb", "echo")}
	c.Identities = []Identity{{ID: "limited", Name: "limited", Revision: 1, AllowedTools: &allowed}}
	c.MCPServers = []MCPConfig{{Name: "tb", Transport: "stdio", Command: python, Args: []string{script}, Enabled: true, AllowModel: true, VisualCanvas: true, Tools: []string{"browser_visual", "echo"}}}
	if err = a.saveConfig(c); err != nil {
		t.Fatal(err)
	}
	c = a.config()
	s, _ := a.create(a.dir, "local", "owner", nil)
	other, _ := a.create(a.dir, "local", "other", nil)
	limited, e := a.createProfile(a.dir, "local", "limited", nil, "limited", "", "")
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	defer func() { a.mu.Lock(); a.clearVisualMCPSessionLocked(""); a.mu.Unlock() }()
	scope := bindToolContext(s, c)
	key := visualKey{s.ID, "tb"}
	tools, temporary := a.importMCP(ctx, s, c)
	if len(temporary) != 0 || len(tools) != 2 {
		t.Fatal("visual child not leased", len(temporary), len(tools))
	}
	first := tools[mcpAlias("tb", "echo")]
	pid, e := a.callOwnedMCPText(ctx, s.ID, first, Obj{})
	if e != nil {
		t.Fatal(e)
	}
	a.finishVisualMCP(scope, true)
	a.mu.Lock()
	lease := a.visualMCP[key]
	generation := lease.idleGeneration
	a.mu.Unlock()
	if !first.client.visualAlive() {
		t.Fatal("owner lost child after successful turn")
	}
	tools, temporary = a.importMCP(ctx, s, c)
	second := tools[mcpAlias("tb", "echo")]
	pid2, e := a.callOwnedMCPText(ctx, s.ID, second, Obj{})
	if e != nil || first.client != second.client || pid != pid2 || len(temporary) != 0 {
		t.Fatal("child not reused", e)
	}
	a.finishVisualMCP(scope, true)
	a.mu.Lock()
	a.expireVisualMCPLocked(key, lease, generation) // stale queued timer from prior idle interval
	if a.visualMCP[key] != lease {
		a.mu.Unlock()
		t.Fatal("stale timer closed new idle interval")
	}
	a.mu.Unlock()
	limitedTools, temp := a.importMCP(ctx, limited, c)
	if len(limitedTools) != 0 || len(temp) != 0 {
		t.Fatal("non-retained limited session bypassed owner reservation")
	}
	denied, temporary := a.importMCP(ctx, other, c)
	if len(denied) != 0 || len(temporary) != 0 {
		t.Fatal("other session inherited browser client")
	}
	osess, _ := a.get(other.ID)
	if len(osess.Events) == 0 || !strings.Contains(osess.Events[len(osess.Events)-1].Text, "owned by another session") {
		t.Fatal("missing clear ownership error")
	}
	if len(a.visualSessionServers(s.ID)) != 1 || len(a.visualSessionServers(other.ID)) != 0 {
		t.Fatal("wrong owner state")
	}
	if e = a.releaseVisualSession(s.ID); e != nil {
		t.Fatal(e)
	}
	select {
	case <-first.client.peer.done:
	case <-ctx.Done():
		t.Fatal("release did not close child")
	}
	if _, e = first.call(ctx, Obj{}); e == nil {
		t.Fatal("closed client unexpectedly usable")
	}
	limitedTools, temp = a.importMCP(ctx, limited, c)
	limitedClient := limitedTools[mcpAlias("tb", "echo")]
	if len(temp) != 0 || limitedClient.client == nil || sessionToolAllowed(c, limited, mcpAlias("tb", "browser_visual")) {
		t.Fatal("bad temporary limited lease")
	}
	if _, e = a.callOwnedMCPText(ctx, limited.ID, limitedClient, Obj{}); e != nil {
		t.Fatal(e)
	}
	a.finishVisualMCP(bindToolContext(limited, c), true)
	select {
	case <-limitedClient.client.peer.done:
	case <-ctx.Done():
		t.Fatal("non-retained temporary child not closed")
	}
	tools, temporary = a.importMCP(ctx, other, c)
	third := tools[mcpAlias("tb", "echo")]
	if len(temporary) != 0 || third.client == nil || third.client == first.client {
		t.Fatal("new session did not create independent child")
	}
	pid3, e := a.callOwnedMCPText(ctx, other.ID, third, Obj{})
	if e != nil || pid3 == pid {
		t.Fatal("new session reused process", e)
	}
	a.finishVisualMCP(bindToolContext(other, c), true)
	// Configuration change revokes all session-owned processes.
	c.Sandbox.TrustedPeers = false
	if e = a.saveConfig(c); e != nil {
		t.Fatal(e)
	}
	select {
	case <-third.client.peer.done:
	case <-ctx.Done():
		t.Fatal("revoke did not close child")
	}
	if len(a.visualSessionServers(other.ID)) != 0 {
		t.Fatal("released session still advertises lease")
	}
}

func TestVisualMCPRequiresNegotiatedSchema(t *testing.T) {
	python, e := exec.LookPath("python3")
	if e != nil {
		t.Skip("Python unavailable")
	}
	a := appTest(t)
	script := filepath.Join(a.dir, "legacy.py")
	source := strings.ReplaceAll(visualMCPFixture, `"canvas_protocol":{"const":1}`, `"motion":{"type":"boolean"}`)
	if e = os.WriteFile(script, []byte(source), 0600); e != nil {
		t.Fatal(e)
	}
	c := a.config()
	c.Sandbox.TrustedPeers = true
	c.MCPServers = []MCPConfig{{Name: "tb", Transport: "stdio", Command: python, Args: []string{script}, Enabled: true, AllowModel: true, VisualCanvas: true, Tools: []string{"browser_visual"}}}
	if e = a.saveConfig(c); e != nil {
		t.Fatal(e)
	}
	s, _ := a.create(a.dir, "local", "legacy", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tools, temporary := a.importMCP(ctx, s, a.config())
	if len(tools) != 0 || len(temporary) != 0 || len(a.visualSessionServers(s.ID)) != 0 {
		t.Fatal("unnegotiated visual peer retained")
	}
}

func TestVisualMCPIdleDeadlineNotRenewedByDiscovery(t *testing.T) {
	python, e := exec.LookPath("python3")
	if e != nil {
		t.Skip("Python fixture unavailable")
	}
	a := appTest(t)
	script := filepath.Join(a.dir, "visual-idle.py")
	if e = os.WriteFile(script, []byte(visualMCPFixture), 0600); e != nil {
		t.Fatal(e)
	}
	c := a.config()
	c.Sandbox.TrustedPeers = true
	c.MCPServers = []MCPConfig{{Name: "tb", Transport: "stdio", Command: python, Args: []string{script}, Enabled: true, AllowModel: true, VisualCanvas: true, Tools: []string{"browser_visual", "echo"}}}
	if e = a.saveConfig(c); e != nil {
		t.Fatal(e)
	}
	c = a.config()
	s, _ := a.create(a.dir, "local", "owner", nil)
	other, _ := a.create(a.dir, "local", "other", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	defer func() { a.mu.Lock(); a.clearVisualMCPSessionLocked(""); a.mu.Unlock() }()
	start := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	now := start
	a.mu.Lock()
	a.nowVisualMCP = func() time.Time { return now }
	a.mu.Unlock()
	scope := bindToolContext(s, c)
	key := visualKey{s.ID, "tb"}
	tools, _ := a.importMCP(ctx, s, c)
	first := tools[mcpAlias("tb", "echo")]
	if first.client == nil {
		t.Fatal("missing initial tool")
	}
	if _, e = a.callOwnedMCPText(ctx, s.ID, first, Obj{}); e != nil {
		t.Fatal(e)
	}
	a.finishVisualMCP(scope, true)
	a.mu.Lock()
	l := a.visualMCP[key]
	generation := l.idleGeneration
	deadline := l.lastUsed.Add(visualMCPIdleTTL)
	now = start.Add(9 * time.Minute)
	a.mu.Unlock()
	// A pure-text turn discovers tools but executes none.
	tools, _ = a.importMCP(ctx, s, c)
	if tools[mcpAlias("tb", "echo")].client != first.client {
		t.Fatal("lease not reused before deadline")
	}
	a.finishVisualMCP(scope, true)
	a.mu.Lock()
	if a.visualMCP[key] != l || l.idleGeneration != generation || l.lastUsed.Add(visualMCPIdleTTL) != deadline {
		a.mu.Unlock()
		t.Fatal("discovery-only turn renewed lease")
	}
	a.mu.Unlock()
	denied, _ := a.importMCP(ctx, other, c)
	if len(denied) != 0 {
		t.Fatal("other session inherited before expiry")
	}
	// Begin another discovery-only turn and let original timer fire during
	// its model inference: active turn is not the same as active tool use.
	tools, _ = a.importMCP(ctx, s, c)
	if tools[mcpAlias("tb", "echo")].client != first.client {
		t.Fatal("missing retained discovery")
	}
	a.mu.Lock()
	now = deadline
	a.expireVisualMCPLocked(key, l, generation)
	if a.visualMCP[key] != nil {
		a.mu.Unlock()
		t.Fatal("deadline suspended by text-only turn")
	}
	a.mu.Unlock()
	select {
	case <-first.client.peer.done:
	case <-ctx.Done():
		t.Fatal("expired child not closed")
	}
	if _, e = a.callOwnedMCPText(ctx, s.ID, first, Obj{}); e == nil {
		t.Fatal("expired tool silently ran")
	}
	a.finishVisualMCP(scope, true)
	// New session gets a fresh process only, no transferred grant.
	tools, _ = a.importMCP(ctx, other, c)
	next := tools[mcpAlias("tb", "echo")]
	if next.client == nil || next.client == first.client {
		t.Fatal("new owner did not get independent process")
	}
	a.finishVisualMCP(bindToolContext(other, c), true) // discovery alone closes new unused lease
	select {
	case <-next.client.peer.done:
	case <-ctx.Done():
		t.Fatal("discovery-only process kept alive")
	}
}

func TestVisualMCPGUIStartupReservation(t *testing.T) {
	python, e := exec.LookPath("python3")
	if e != nil {
		t.Skip("Python unavailable")
	}
	a := appTest(t)
	script := filepath.Join(a.dir, "gui.py")
	marker := filepath.Join(a.dir, "entered")
	gate := filepath.Join(a.dir, "gate")
	source := strings.Replace(visualMCPFixture, `elif method=="tools/list":`, `elif method=="tools/list":
        import time
        open(sys.argv[1],"w").close()
        end=time.monotonic()+5
        while not os.path.exists(sys.argv[2]) and time.monotonic()<end:time.sleep(.01)`, 1)
	if e = os.WriteFile(script, []byte(source), 0600); e != nil {
		t.Fatal(e)
	}
	c := a.config()
	c.Sandbox.TrustedPeers = true
	c.MCPServers = []MCPConfig{{Name: "tb", Transport: "stdio", Command: python, Args: []string{script, marker, gate}, Enabled: true, AllowModel: true, VisualCanvas: true, Tools: []string{"browser_visual", "echo"}}}
	if e = a.saveConfig(c); e != nil {
		t.Fatal(e)
	}
	c = a.config()
	s, _ := a.create(a.dir, "local", "model", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	defer func() { a.mu.Lock(); a.clearVisualMCPSessionLocked(""); a.mu.Unlock() }()
	gui := make(chan error, 1)
	go func() { _, e := a.mcpOperation(ctx, Obj{"server": "tb", "operation": "inspect"}); gui <- e }()
	for end := time.Now().Add(3 * time.Second); ; {
		if _, e = os.Stat(marker); e == nil {
			break
		}
		if time.Now().After(end) {
			t.Fatal("GUI child did not enter tool discovery")
		}
		time.Sleep(10 * time.Millisecond)
	}
	tools, temp := a.importMCP(ctx, s, c)
	if len(tools) != 0 || len(temp) != 0 {
		t.Fatal("model started overlapping GUI visual stdio child")
	}
	if e = os.WriteFile(gate, []byte("go"), 0600); e != nil {
		t.Fatal(e)
	}
	select {
	case e = <-gui:
		if e != nil {
			t.Fatal(e)
		}
	case <-ctx.Done():
		t.Fatal("GUI inspect never completed")
	}
	a.mu.Lock()
	n := len(a.visualMCP)
	a.mu.Unlock()
	if n != 0 {
		t.Fatal("GUI reservation leaked")
	}
	tools, temp = a.importMCP(ctx, s, c)
	if len(tools) != 2 || len(temp) != 0 {
		t.Fatal("fresh model owner not admitted")
	}
	peer := tools[mcpAlias("tb", "echo")].client.peer
	a.finishVisualMCP(bindToolContext(s, c), true)
	select {
	case <-peer.done:
	case <-ctx.Done():
		t.Fatal("discovery-only child leaked after GUI test")
	}
}

func TestVisualMCPInheritedOutputDiscoveryTimeout(t *testing.T) {
	python, e := exec.LookPath("python3")
	if e != nil {
		t.Skip("Python unavailable")
	}
	a := appTest(t)
	script := filepath.Join(a.dir, "inherit.py")
	source := strings.Replace(visualMCPFixture, `elif method=="tools/call":`, `elif method=="tools/call":
        import subprocess
        subprocess.Popen([sys.executable,"-c","import time; time.sleep(30)"])
        r["result"]={"content":[{"type":"text","text":"leader exits"}]}
        print(json.dumps(r),flush=True)
        sys.exit(0)`, 1)
	if e = os.WriteFile(script, []byte(source), 0600); e != nil {
		t.Fatal(e)
	}
	c := a.config()
	c.Sandbox.TrustedPeers = true
	c.MCPServers = []MCPConfig{{Name: "tb", Transport: "stdio", Command: python, Args: []string{script}, Enabled: true, AllowModel: true, VisualCanvas: true, Tools: []string{"browser_visual", "echo"}}}
	if e = a.saveConfig(c); e != nil {
		t.Fatal(e)
	}
	c = a.config()
	s, _ := a.create(a.dir, "local", "owner", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	defer func() { a.mu.Lock(); a.clearVisualMCPSessionLocked(""); a.mu.Unlock() }()
	tools, _ := a.importMCP(ctx, s, c)
	first := tools[mcpAlias("tb", "echo")]
	if first.client == nil {
		t.Fatal("fixture absent")
	}
	if _, e = a.callOwnedMCPText(ctx, s.ID, first, Obj{}); e != nil {
		t.Fatal(e)
	}
	a.finishVisualMCP(bindToolContext(s, c), true)
	// The inherited stdout keeps the scanner alive after actual leader exit.
	select {
	case <-first.client.peer.done:
		t.Fatal("fixture must retain inherited stdout")
	case <-time.After(100 * time.Millisecond):
	}
	first.client.visualListTimeout = 150 * time.Millisecond
	started := time.Now()
	tools, temp := a.importMCP(ctx, s, c)
	if len(tools) != 0 || len(temp) != 0 || time.Since(started) > 2*time.Second {
		t.Fatal("dead leader discovery not bounded")
	}
	select {
	case <-first.client.peer.done:
	case <-ctx.Done():
		t.Fatal("timed-out inherited child group not closed")
	}
	if len(a.visualSessionServers(s.ID)) != 0 {
		t.Fatal("dead lease retained")
	}
}

func TestVisualMCPHungToolTimeout(t *testing.T) {
	python, e := exec.LookPath("python3")
	if e != nil {
		t.Skip("Python unavailable")
	}
	a := appTest(t)
	script := filepath.Join(a.dir, "hang.py")
	source := strings.Replace(visualMCPFixture, `elif method=="tools/call":`, `elif method=="tools/call":
        import time
        time.sleep(30)`, 1)
	if e = os.WriteFile(script, []byte(source), 0600); e != nil {
		t.Fatal(e)
	}
	c := a.config()
	c.Sandbox.TrustedPeers = true
	c.MCPServers = []MCPConfig{{Name: "tb", Transport: "stdio", Command: python, Args: []string{script}, Enabled: true, AllowModel: true, VisualCanvas: true, Tools: []string{"browser_visual", "echo"}}}
	if e = a.saveConfig(c); e != nil {
		t.Fatal(e)
	}
	c = a.config()
	s, _ := a.create(a.dir, "local", "owner", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	defer func() { a.mu.Lock(); a.clearVisualMCPSessionLocked(""); a.mu.Unlock() }()
	tools, _ := a.importMCP(ctx, s, c)
	first := tools[mcpAlias("tb", "echo")]
	if first.client == nil {
		t.Fatal("fixture absent")
	}
	first.client.visualCallTimeout = 150 * time.Millisecond
	started := time.Now()
	_, e = a.callOwnedMCPText(ctx, s.ID, first, Obj{})
	if !errors.Is(e, context.DeadlineExceeded) || time.Since(started) > 2*time.Second {
		t.Fatal("hung tool not bounded", e)
	}
	a.visualMCPCallFailure(visualKey{s.ID, "tb"}, first.client, e)
	select {
	case <-first.client.peer.done:
	case <-ctx.Done():
		t.Fatal("hung tool process not closed")
	}
	if len(a.visualSessionServers(s.ID)) != 0 {
		t.Fatal("hung lease retained")
	}
}
