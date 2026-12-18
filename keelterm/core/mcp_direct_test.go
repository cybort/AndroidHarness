package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMCPDirectEras(t *testing.T) {
	for _, transport := range []string{"stdio", "http"} {
		for _, era := range []string{"legacy", "modern", "dual"} {
			t.Run(transport+"/"+era, func(t *testing.T) {
				cfg := MCPConfig{Name: "fixture", Transport: transport, Enabled: true, Tools: []string{"echo"}}
				switch transport {
				case "stdio":
					cfg.Command = "python3"
					path, _ := filepath.Abs("examples/mock-mcp.py")
					cfg.Args = []string{path, era}
				case "http":
					var mu sync.Mutex
					initialized := false
					h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						mu.Lock()
						defer mu.Unlock()
						if r.Method == "DELETE" {
							if era != "legacy" || r.Header.Get("Mcp-Session-Id") != "legacy-session" {
								t.Error("unexpected DELETE")
							}
							return
						}
						var q RPC
						if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
							t.Error(err)
							return
						}
						modern := r.Header.Get("MCP-Protocol-Version") == modernMCPVersion
						if modern && (obj(q.Params["_meta"])["io.modelcontextprotocol/protocolVersion"] != modernMCPVersion || r.Header.Get("Mcp-Method") != q.Method || r.Header.Get("Mcp-Session-Id") != "") {
							t.Error("invalid modern envelope")
						}
						var result Obj
						switch q.Method {
						case "server/discover":
							if era == "legacy" {
								_ = json.NewEncoder(w).Encode(RPC{Version: "2.0", ID: q.ID, Error: &RPCError{-32601, "method not found"}})
								return
							}
							if !modern {
								t.Error("unversioned discovery")
							}
							result = Obj{"capabilities": Obj{"tools": Obj{}}, "supportedVersions": []string{modernMCPVersion}}
						case "initialize":
							if era != "legacy" {
								t.Error("unexpected legacy handshake")
							}
							w.Header().Set("Mcp-Session-Id", "legacy-session")
							result = Obj{"protocolVersion": "2025-11-25", "capabilities": Obj{"tools": Obj{}}}
						case "notifications/initialized":
							initialized = true
							w.WriteHeader(202)
							return
						case "tools/list", "tools/call":
							if modern != (era != "legacy") {
								t.Error("wrong negotiated era")
							}
							if !modern && (!initialized || r.Header.Get("Mcp-Session-Id") != "legacy-session") {
								t.Error("missing established legacy session")
							}
							if q.Method == "tools/list" {
								result = Obj{"tools": []Obj{{"name": "echo", "inputSchema": Obj{"type": "object", "properties": Obj{"optional": Obj{"type": "string", "x-mcp-header": "Optional"}}}}}}
							} else {
								if modern && r.Header.Get("Mcp-Name") != "echo" {
									t.Error("missing tool name header")
								}
								if modern && (r.Header.Get("Mcp-Param-Optional") != "" || func() bool { v, ok := obj(q.Params["arguments"])["optional"]; return !ok || v != nil }()) {
									t.Error("null argument not preserved without header")
								}
								result = Obj{"content": []Obj{{"type": "text", "text": obj(q.Params["arguments"])["value"]}}}
							}
						default:
							t.Error("unexpected method", q.Method)
						}
						if modern {
							result["resultType"] = "complete"
						}
						w.Header().Set("Content-Type", "application/json")
						_ = json.NewEncoder(w).Encode(RPC{Version: "2.0", ID: q.ID, Result: result})
					}))
					defer h.Close()
					cfg.URL = h.URL
				}
				a := appTest(t)
				c := a.config()
				c.Sandbox.AllowRemoteMCP = true
				c.Sandbox.TrustedPeers = true
				c.MCPServers = []MCPConfig{cfg}
				if err := a.saveConfig(c); err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
				defer cancel()
				got, err := a.mcpOperation(ctx, Obj{"server": "fixture", "operation": "inspect"})
				if err != nil {
					t.Fatal(err)
				}
				want := modernMCPVersion
				if era == "legacy" {
					want = "2025-11-25"
				}
				if got["protocolVersion"] != want || len(got["tools"].([]Obj)) != 1 {
					t.Fatal(got)
				}
				got, err = a.mcpOperation(ctx, Obj{"server": "fixture", "operation": "tools/call", "name": "echo", "arguments": Obj{"value": "unique echo", "optional": nil}})
				if err != nil || !strings.Contains(fmt.Sprint(got), "unique echo") {
					t.Fatal(got, err)
				}
			})
		}
	}
}

func TestMCPModernErrorsNeverRepeatToolCall(t *testing.T) {
	var mu sync.Mutex
	calls, initialized := 0, 0
	mode := "unsupported"
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		var q RPC
		_ = json.NewDecoder(r.Body).Decode(&q)
		switch q.Method {
		case "server/discover":
			if mode == "unsupported" {
				w.WriteHeader(400)
				fmt.Fprint(w, `{"jsonrpc":"2.0","id":null,"error":{"code":-32022,"message":"Unsupported protocol version","data":{"supported":["2027-03-30"]}}}`)
				return
			}
			_ = json.NewEncoder(w).Encode(RPC{Version: "2.0", ID: q.ID, Result: Obj{"resultType": "complete", "supportedVersions": []string{modernMCPVersion}, "capabilities": Obj{"tools": Obj{}}}})
		case "initialize":
			initialized++
			w.WriteHeader(500)
		case "tools/call":
			calls++
			_ = json.NewEncoder(w).Encode(RPC{Version: "2.0", ID: q.ID, Result: Obj{"resultType": "input_required", "requestState": "not-supported"}})
		}
	}))
	defer h.Close()
	cfg := MCPConfig{Name: "fixture", Transport: "http", URL: h.URL}
	ctx := context.Background()
	if m, err := newMCP(ctx, cfg, os.TempDir()); err == nil {
		m.close()
		t.Fatal("negotiation must fail")
	}
	mu.Lock()
	mode = "modern"
	mu.Unlock()
	m, err := newMCP(ctx, cfg, os.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer m.close()
	if _, err = m.call(ctx, "tools/call", Obj{"name": "echo"}); err == nil {
		t.Fatal("ambiguous call must fail")
	}
	mu.Lock()
	defer mu.Unlock()
	if calls != 1 || initialized != 0 {
		t.Fatalf("calls=%d initialized=%d", calls, initialized)
	}
}

func TestMCPDirectKeelTermLegacyHTTP(t *testing.T) {
	server := appTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	ready := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- server.serveGUIContext(ctx, 0, true, func(url string) { ready <- strings.SplitN(url, "#", 2)[0] })
	}()
	defer func() { cancel(); <-done }()
	var url string
	select {
	case url = <-ready:
	case <-ctx.Done():
		t.Fatal("GUI did not become ready")
	}
	t.Setenv("KEELTERM_TEST_PEER_TOKEN", server.config().MCPToken)
	m, e := newMCP(ctx, MCPConfig{Name: "local", Transport: "http", URL: url + "/mcp", KeyEnv: "KEELTERM_TEST_PEER_TOKEN"}, server.dir)
	if e != nil {
		t.Fatal(e)
	}
	defer m.close()
	if m.version != "2025-11-25" {
		t.Fatalf("got protocol %s", m.version)
	}
	if _, e = m.list(ctx, "tools/list", "tools"); e != nil {
		t.Fatal(e)
	}
}
