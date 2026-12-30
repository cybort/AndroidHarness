package main

import (
	"context"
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
	c.MCPServers = []MCPConfig{{Name: "tb", Transport: "stdio", Command: python, Args: []string{script}, Enabled: true, AllowModel: true, VisualCanvas: true, Tools: []string{"browser_visual", "echo"}}}
	if err = a.saveConfig(c); err != nil {
		t.Fatal(err)
	}
	c = a.config()
	s, _ := a.create(a.dir, "local", "owner", nil)
	other, _ := a.create(a.dir, "local", "other", nil)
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
	a.markVisualMCPUsed(s.ID, first.client)
	pid, e := first.call(ctx, Obj{})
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
	pid2, e := second.call(ctx, Obj{})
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
	tools, temporary = a.importMCP(ctx, other, c)
	third := tools[mcpAlias("tb", "echo")]
	a.markVisualMCPUsed(other.ID, third.client)
	if len(temporary) != 0 || third.client == nil || third.client == first.client {
		t.Fatal("new session did not create independent child")
	}
	pid3, e := third.call(ctx, Obj{})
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
