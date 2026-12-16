package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"keelterm/collab"
)

func TestCollabACPResultCurrentTurnOnly(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	for _, version := range []int{1, 2} {
		t.Run(fmt.Sprint(version), func(t *testing.T) {
			a := appTest(t)
			script := filepath.Join(t.TempDir(), "peer.py")
			code := fmt.Sprintf(`import json, sys
version = %d
def send(**payload):
    print(json.dumps(dict(jsonrpc="2.0", **payload)), flush=True)
def update(session, kind, **u):
    send(method="session/update", params=dict(sessionId=session, update=dict(sessionUpdate=kind, **u)))
def chunk(session, text):
    update(session, "agent_message_chunk", content=dict(type="text", text=text))
for line in sys.stdin:
    q = json.loads(line)
    call, p = q["method"], q["params"]
    if call == "initialize":
        send(id=q["id"], result=dict(protocolVersion=version, agentCapabilities=dict(loadSession=True), capabilities=dict(session={})))
    elif call in ("session/load", "session/resume"):
        chunk("room-peer", "old conversation")
        if version == 2:
            update("room-peer", "replay_complete")
            update("room-peer", "state_update", state="idle")
        send(id=q["id"], result={})
    elif call == "session/prompt":
        if version == 2:
            send(id=q["id"], result=dict(messageId="fresh-request"))
            update("room-peer", "state_update", state="idle")
            update("room-peer", "state_update", state="running")
        chunk("different-session", "unrelated conversation")
        chunk("room-peer", "current ")
        chunk("room-peer", "answer")
        if version == 1:
            send(id=q["id"], result=dict(stopReason="end_turn"))
        else:
            update("room-peer", "state_update", state="idle", stopReason="end_turn")
        chunk("room-peer", "outside finished turn")
`, version)
			if err := os.WriteFile(script, []byte(code), 0600); err != nil {
				t.Fatal(err)
			}
			cfg := a.config()
			cfg.Sandbox.TrustedPeers = true
			cfg.Agents = []Agent{{Name: "fixture", Command: python, Args: []string{script}, ProtocolVersion: version}}
			if err := a.saveConfig(cfg); err != nil {
				t.Fatal(err)
			}
			s, err := a.create(a.dir, "fixture", "test", nil)
			if err != nil {
				t.Fatal(err)
			}
			a.mu.Lock()
			a.sessions[s.ID].RemoteID = "room-peer"
			snapshot := clone(a.sessions[s.ID])
			a.mu.Unlock()
			t.Cleanup(func() {
				a.mu.Lock()
				p := a.peers[s.ID]
				a.mu.Unlock()
				if p != nil {
					p.close()
					<-p.done
				}
			})
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			result, err := a.collabACP(ctx, snapshot, collab.Envelope{From: "caller"})
			if err != nil || result != "current answer" {
				t.Fatalf("result = %q, err = %v; want only current answer", result, err)
			}
		})
	}
}

func TestCollabACPResultRequiresV2ForegroundBoundary(t *testing.T) {
	c := acpResultCapture{rpcID: "1", sessionID: "test", version: 2}
	c.reply(RPC{ID: json.RawMessage("1"), Result: Obj{"messageId": "current"}})
	c.update(Obj{"sessionId": "test", "update": Obj{"sessionUpdate": "agent_message_chunk", "content": Obj{"type": "text", "text": "unattributed"}}})
	c.update(Obj{"sessionId": "test", "update": Obj{"sessionUpdate": "state_update", "state": "idle"}})
	c.finish()
	if c.result != "" {
		t.Fatalf("unexpected unattributed result: %q", c.result)
	}
}
