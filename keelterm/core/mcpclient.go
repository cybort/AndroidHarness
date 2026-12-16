package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"strings"
	"time"
)

type MCPConfig struct {
	Name       string   `json:"name"`
	Transport  string   `json:"transport"`
	Command    string   `json:"command,omitempty"`
	Args       []string `json:"args,omitempty"`
	URL        string   `json:"url,omitempty"`
	KeyEnv     string   `json:"keyEnv,omitempty"`
	Enabled    bool     `json:"enabled"`
	AllowModel bool     `json:"allowModel"`
	AllowACP   bool     `json:"allowAcp"`
	Tools      []string `json:"tools"`
}
type MCPClient struct {
	cfg              MCPConfig
	peer             *Peer
	http             *http.Client
	version, session string
	seq              int
	cwd              string
	capabilities     Obj
}

func validateMCP(c Config) error {
	seen := map[string]bool{}
	for _, m := range c.MCPServers {
		if !nameRE.MatchString(m.Name) || len(m.Name) > 24 || seen[m.Name] {
			return fmt.Errorf("invalid MCP server %q", m.Name)
		}
		seen[m.Name] = true
		switch m.Transport {
		case "stdio":
			if m.Command == "" {
				return errors.New("MCP command required")
			}
		case "http":
			u, e := url.Parse(m.URL)
			if e != nil || u.Host == "" || u.User != nil || (u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1"))) {
				return errors.New("MCP HTTP requires HTTPS or loopback HTTP")
			}
		default:
			return errors.New("unsupported MCP transport")
		}
	}
	return nil
}
func newMCP(ctx context.Context, c MCPConfig, cwd string) (*MCPClient, error) {
	m := &MCPClient{cfg: c, cwd: cwd, http: &http.Client{Timeout: 120 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	if c.Transport == "stdio" {
		p, e := startPeer(Agent{Name: c.Name, Command: c.Command, Args: c.Args}, cwd, func(Obj) {}, func(Obj) Obj { return Obj{"outcome": Obj{"outcome": "cancelled"}} })
		if e != nil {
			return nil, e
		}
		m.peer = p
	}
	r, e := m.call(ctx, "initialize", Obj{"protocolVersion": "2025-11-25", "capabilities": Obj{}, "clientInfo": Obj{"name": "keelterm", "version": "0.5.3-preview"}})
	if e != nil {
		m.close()
		return nil, e
	}
	m.capabilities = obj(r["capabilities"])
	m.version = str(r["protocolVersion"])
	switch m.version {
	case "2025-03-26", "2025-06-18", "2025-11-25":
	default:
		m.close()
		return nil, fmt.Errorf("unsupported negotiated MCP version %q", m.version)
	}
	if e = m.notify(ctx, "notifications/initialized", nil); e != nil {
		m.close()
		return nil, e
	}
	return m, nil
}
func (m *MCPClient) call(ctx context.Context, method string, params Obj) (Obj, error) {
	if m.peer != nil {
		return m.peer.call(ctx, method, params)
	}
	m.seq++
	v, e := m.request(ctx, "POST", RPC{Version: "2.0", ID: json.RawMessage(fmt.Sprint(m.seq)), Method: method, Params: params})
	if e != nil {
		return nil, e
	}
	if v.Error != nil {
		return nil, v.Error
	}
	if len(v.ID) == 0 || string(v.ID) != fmt.Sprint(m.seq) {
		return nil, errors.New("MCP response ID mismatch")
	}
	return obj(v.Result), nil
}
func (m *MCPClient) notify(ctx context.Context, method string, params Obj) error {
	if m.peer != nil {
		return m.peer.wire.send(RPC{Version: "2.0", Method: method, Params: params})
	}
	_, e := m.request(ctx, "POST", RPC{Version: "2.0", Method: method, Params: params})
	return e
}
func (m *MCPClient) request(ctx context.Context, method string, q RPC) (RPC, error) {
	var zero RPC
	b, _ := json.Marshal(q)
	var body io.Reader = bytes.NewReader(b)
	if method == "DELETE" {
		body = nil
	}
	req, e := http.NewRequestWithContext(ctx, method, m.cfg.URL, body)
	if e != nil {
		return zero, e
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if m.version != "" {
		req.Header.Set("MCP-Protocol-Version", m.version)
	}
	if m.session != "" {
		req.Header.Set("Mcp-Session-Id", m.session)
	}
	if key := os.Getenv(m.cfg.KeyEnv); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	res, e := m.http.Do(req)
	if e != nil {
		return zero, e
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		return zero, fmt.Errorf("MCP HTTP %d", res.StatusCode)
	}
	if q.Method == "initialize" {
		m.session = res.Header.Get("Mcp-Session-Id")
	}
	if len(q.ID) == 0 {
		return zero, nil
	}
	if strings.Contains(res.Header.Get("Content-Type"), "text/event-stream") {
		e = readSSE(res.Body, func(s string) error {
			var v RPC
			if e := json.Unmarshal([]byte(s), &v); e != nil {
				return e
			}
			if v.Method == "" && string(v.ID) == string(q.ID) {
				zero = v
				return errStreamDone
			}
			if v.Method != "" && len(v.ID) > 0 {
				return errors.New("MCP server-initiated requests not supported")
			}
			return nil
		})
		if errors.Is(e, errStreamDone) {
			return zero, nil
		}
		if e != nil {
			return zero, e
		}
		return zero, errors.New("MCP stream ended without response")
	}
	e = json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&zero)
	return zero, e
}
func (m *MCPClient) close() {
	if m.peer != nil {
		m.peer.close()
		return
	}
	if m.session != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, _ = m.request(ctx, "DELETE", RPC{})
	}
}
func (m *MCPClient) list(ctx context.Context, method, key string) ([]Obj, error) {
	out := []Obj{}
	cursor := ""
	for i := 0; i < 32; i++ {
		p := Obj{}
		if cursor != "" {
			p["cursor"] = cursor
		}
		r, e := m.call(ctx, method, p)
		if e != nil {
			return nil, e
		}
		for _, x := range arr(r[key]) {
			out = append(out, obj(x))
		}
		next := str(r["nextCursor"])
		if next == "" {
			return out, nil
		}
		if next == cursor {
			return nil, errors.New("MCP repeated cursor")
		}
		cursor = next
	}
	return nil, errors.New("MCP pagination limit")
}

type importedTool struct {
	client *MCPClient
	name   string
	def    Obj
}

func mcpPrefix(server string) string       { return "mcp_" + server + "_" }
func qualifiedPrefix(server string) string { return fmt.Sprintf("mcp-%d_%s_", len(server), server) }
func mcpAlias(server, tool string) string {
	if strings.ContainsAny(server+tool, "_") {
		return qualifiedPrefix(server) + tool
	}
	return mcpPrefix(server) + tool
}
func allowedMCPTool(c MCPConfig, name string) bool {
	for _, n := range c.Tools {
		if n == name || n == "*" {
			return true
		}
	}
	return false
}
func (a *App) importMCP(ctx context.Context, s *Session, c Config) (map[string]importedTool, []*MCPClient) {
	out := map[string]importedTool{}
	clients := []*MCPClient{}
	selected := map[string]bool{}
	for _, n := range s.MCP {
		selected[n] = true
	}
	for _, m := range c.MCPServers {
		if !m.Enabled || !(m.AllowModel || selected[m.Name] && m.AllowACP) || !mcpPolicyAllowed(c, m) || !sessionMCPAllowed(c, s, m) {
			continue
		}
		cl, e := newMCP(ctx, m, s.Cwd)
		if e != nil {
			a.emit(s.ID, "error", "MCP "+m.Name+": "+e.Error(), nil)
			continue
		}
		clients = append(clients, cl)
		tools, e := cl.list(ctx, "tools/list", "tools")
		if e != nil {
			a.emit(s.ID, "error", "MCP "+m.Name+": "+e.Error(), nil)
			continue
		}
		for _, d := range tools {
			n := str(d["name"])
			if !allowedMCPTool(m, n) || !nameRE.MatchString(n) {
				continue
			}
			alias := mcpAlias(m.Name, n)
			if len(alias) > 64 {
				continue
			}
			collision := false
			for _, t := range c.Tools {
				if t.Name == alias {
					collision = true
				}
			}
			if collision {
				continue
			}
			if _, ok := out[alias]; ok {
				continue
			}
			out[alias] = importedTool{cl, n, Obj{"name": alias, "description": str(d["description"]), "inputSchema": d["inputSchema"]}}
		}
	}
	return out, clients
}
func (t importedTool) call(ctx context.Context, args Obj) (string, error) {
	r, e := t.client.call(ctx, "tools/call", Obj{"name": t.name, "arguments": args})
	if e != nil {
		return "", e
	}
	b, e := json.Marshal(r)
	if e != nil {
		return "", e
	}
	if len(b) > 256<<10 {
		return string(b[:256<<10]) + "\n[truncated]", errors.New("MCP tool output truncated")
	}
	if r["isError"] == true {
		return string(b), errors.New("MCP tool reported error")
	}
	return string(b), nil
}

// Incoming ACP definitions must exactly match a locally approved registry entry; no arbitrary process launch or injected headers/env.
func (a *App) approveInbound(v any) ([]string, error) {
	out := []string{}
	c := a.config()
	for _, raw := range arr(v) {
		p := obj(raw)
		found := false
		for _, m := range c.MCPServers {
			if !m.Enabled || !m.AllowACP || m.Name != str(p["name"]) {
				continue
			}
			if m.Transport == "stdio" && (str(p["type"]) == "" || str(p["type"]) == "stdio") && str(p["command"]) == m.Command && len(arr(p["env"])) == 0 {
				args := []string{}
				for _, v := range arr(p["args"]) {
					args = append(args, str(v))
				}
				expected := append([]string{}, m.Args...)
				found = reflect.DeepEqual(args, expected)
			} else if m.Transport == "http" && str(p["type"]) == "http" && str(p["url"]) == m.URL && len(arr(p["headers"])) == 0 {
				found = true
			}
			if found {
				out = append(out, m.Name)
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("inbound MCP not locally approved: %s", str(p["name"]))
		}
	}
	return out, nil
}

// GUI-only operations, with the same explicit per-server tool allowlist as the agent loop.
func (a *App) mcpOperation(ctx context.Context, p Obj) (Obj, error) {
	c := a.config()
	var found *MCPConfig
	for _, m := range c.MCPServers {
		if m.Name == str(p["server"]) && m.Enabled {
			x := m
			found = &x
			break
		}
	}
	if found == nil || !mcpPolicyAllowed(c, *found) {
		return nil, errors.New("MCP server not enabled or trusted transport not authorized")
	}
	cwd := a.dir
	if id := str(p["id"]); id != "" {
		s, e := a.get(id)
		if e != nil {
			return nil, e
		}
		cwd = s.Cwd
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	m, e := newMCP(ctx, *found, cwd)
	if e != nil {
		return nil, e
	}
	defer m.close()
	op := str(p["operation"])
	switch op {
	case "inspect":
		out := Obj{"protocolVersion": m.version, "capabilities": m.capabilities}
		for _, pair := range [][3]string{{"tools", "tools/list", "tools"}, {"resources", "resources/list", "resources"}, {"resources", "resources/templates/list", "resourceTemplates"}, {"prompts", "prompts/list", "prompts"}} {
			if m.capabilities[pair[0]] == nil {
				continue
			}
			xs, e := m.list(ctx, pair[1], pair[2])
			if e != nil {
				return nil, e
			}
			if pair[2] == "tools" {
				filtered := []Obj{}
				for _, d := range xs {
					if allowedMCPTool(*found, str(d["name"])) {
						filtered = append(filtered, d)
					}
				}
				xs = filtered
			}
			out[pair[2]] = xs
		}
		return out, nil
	case "tools/call":
		if !allowedMCPTool(*found, str(p["name"])) {
			return nil, errors.New("tool not allowlisted")
		}
		return m.call(ctx, op, Obj{"name": str(p["name"]), "arguments": obj(p["arguments"])})
	case "resources/read":
		if m.capabilities["resources"] == nil {
			return nil, errors.New("resources unsupported")
		}
		return m.call(ctx, op, Obj{"uri": str(p["uri"])})
	case "prompts/get":
		if m.capabilities["prompts"] == nil {
			return nil, errors.New("prompts unsupported")
		}
		return m.call(ctx, op, Obj{"name": str(p["name"]), "arguments": obj(p["arguments"])})
	}
	return nil, errors.New("unsupported MCP operation")
}

func mcpPolicyAllowed(c Config, m MCPConfig) bool {
	if m.Transport == "stdio" {
		return c.Sandbox.TrustedPeers
	}
	return m.Transport == "http" && c.Sandbox.AllowRemoteMCP
}
func (a *App) liveMCPAllowed(old MCPConfig, name string, s *Session) bool {
	c := a.config()
	for _, m := range c.MCPServers {
		if reflect.DeepEqual(m, old) && m.Enabled && mcpPolicyAllowed(c, m) && allowedMCPTool(m, name) {
			if m.AllowModel {
				return true
			}
			for _, n := range s.MCP {
				if m.AllowACP && m.Name == n {
					return true
				}
			}
		}
	}
	return false
}
