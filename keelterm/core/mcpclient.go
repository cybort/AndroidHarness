package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type MCPConfig struct {
	Name         string   `json:"name"`
	Transport    string   `json:"transport"`
	Command      string   `json:"command,omitempty"`
	Args         []string `json:"args,omitempty"`
	URL          string   `json:"url,omitempty"`
	KeyEnv       string   `json:"keyEnv,omitempty"`
	Enabled      bool     `json:"enabled"`
	AllowModel   bool     `json:"allowModel"`
	AllowACP     bool     `json:"allowAcp"`
	VisualCanvas bool     `json:"visualCanvas,omitempty"`
	Tools        []string `json:"tools"`
}
type MCPClient struct {
	cfg                                  MCPConfig
	peer                                 *Peer
	http                                 *http.Client
	version, session                     string
	seq                                  atomic.Int64
	closed                               atomic.Bool
	visualListTimeout, visualCallTimeout time.Duration // optional internal test seams
	modern                               bool
	cwd                                  string
	capabilities                         Obj
	toolHeadersMu                        sync.RWMutex
	toolHeaders                          map[string][]mcpHeaderParam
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
	if c.VisualCanvas && c.Transport == "stdio" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
	}
	m := &MCPClient{cfg: c, cwd: cwd, http: &http.Client{Timeout: 120 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	if c.Transport == "stdio" {
		p, e := startPeerMode(Agent{Name: c.Name, Command: c.Command, Args: c.Args}, cwd, func(Obj) {}, func(Obj) Obj { return Obj{"outcome": Obj{"outcome": "cancelled"}} }, c.VisualCanvas)
		if e != nil {
			return nil, e
		}
		m.peer = p
	}
	m.modern, m.version = true, modernMCPVersion
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	r, e := m.call(probeCtx, "server/discover", nil)
	cancel()
	if e == nil {
		if _, ok := r["capabilities"].(map[string]any); !ok {
			m.close()
			return nil, errors.New("invalid modern MCP discovery result")
		}
		supported := false
		for _, version := range arr(r["supportedVersions"]) {
			supported = supported || version == modernMCPVersion
		}
		if !supported {
			m.close()
			return nil, errors.New("no common modern MCP protocol version")
		}
		m.capabilities = obj(r["capabilities"])
		return m, nil
	}
	if ctx.Err() != nil || !m.legacyProbeError(e) {
		m.close()
		return nil, fmt.Errorf("MCP discovery: %w", e)
	}
	m.modern, m.version = false, ""
	r, e = m.call(ctx, "initialize", Obj{"protocolVersion": "2025-11-25", "capabilities": Obj{}, "clientInfo": Obj{"name": "keelterm", "version": "0.5.3-preview"}})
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

const modernMCPVersion = "2026-07-28"

type mcpHTTPError struct {
	status int
	rpc    *RPCError
}

func (e *mcpHTTPError) Error() string {
	if e.rpc != nil {
		return fmt.Sprintf("MCP HTTP %d: %s", e.status, e.rpc.Message)
	}
	return fmt.Sprintf("MCP HTTP %d", e.status)
}
func (e *mcpHTTPError) Unwrap() error {
	if e.rpc == nil {
		return nil
	}
	return e.rpc
}
func (m *MCPClient) legacyProbeError(err error) bool {
	var rpc *RPCError
	if errors.As(err, &rpc) && (rpc.Code == -32020 || rpc.Code == -32021 || rpc.Code == -32022) {
		return false
	}
	if m.peer != nil {
		return rpc != nil || errors.Is(err, context.DeadlineExceeded)
	}
	if rpc != nil && rpc.Code == -32601 {
		return true
	}
	var status *mcpHTTPError
	return errors.As(err, &status) && (status.status == 400 || status.status == 404 || status.status == 405 || status.status == 422)
}

func (m *MCPClient) call(ctx context.Context, method string, params Obj) (Obj, error) {
	if m.peer != nil && m.cfg.VisualCanvas && method == "tools/call" {
		timeout := m.visualCallTimeout
		if timeout <= 0 {
			timeout = 120 * time.Second
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if m.closed.Load() {
		return nil, errors.New("MCP client closed; start a fresh authorized session")
	}
	if m.modern {
		// Per-request transport metadata is separate from user-supplied arguments.
		p := Obj{}
		for k, v := range params {
			p[k] = v
		}
		p["_meta"] = Obj{
			"io.modelcontextprotocol/protocolVersion":    m.version,
			"io.modelcontextprotocol/clientInfo":         Obj{"name": "keelterm", "version": "0.5.3-preview"},
			"io.modelcontextprotocol/clientCapabilities": Obj{},
		}
		params = p
	}
	if m.peer != nil {
		r, e := m.peer.call(ctx, method, params)
		return m.checkResult(r, e)
	}
	id := fmt.Sprint(m.seq.Add(1))
	v, e := m.request(ctx, "POST", RPC{Version: "2.0", ID: json.RawMessage(id), Method: method, Params: params})
	if e != nil {
		return nil, e
	}
	if v.Version != "2.0" || v.Method != "" || string(v.ID) != id {
		return nil, errors.New("MCP response ID mismatch")
	}
	if v.Error != nil {
		return nil, v.Error
	}
	return m.checkResult(obj(v.Result), nil)
}
func (m *MCPClient) checkResult(r Obj, e error) (Obj, error) {
	if e != nil {
		return nil, e
	}
	if m.modern && str(r["resultType"]) != "complete" {
		return nil, errors.New("MCP result is incomplete, unsupported, or missing resultType; request was not replayed")
	}
	return r, nil
}
func (m *MCPClient) notify(ctx context.Context, method string, params Obj) error {
	if m.peer != nil {
		return m.peer.sendRequest(ctx, RPC{Version: "2.0", Method: method, Params: params})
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
	if m.modern {
		req.Header.Set("Mcp-Method", q.Method)
		switch q.Method {
		case "tools/call", "prompts/get":
			req.Header.Set("Mcp-Name", encodeMCPHeader(str(q.Params["name"])))
		case "resources/read":
			req.Header.Set("Mcp-Name", encodeMCPHeader(str(q.Params["uri"])))
		}
	}
	if m.modern && q.Method == "tools/call" {
		m.toolHeadersMu.RLock()
		headers := m.toolHeaders[str(q.Params["name"])]
		m.toolHeadersMu.RUnlock()
		if e := setMCPParamHeaders(req.Header, headers, obj(q.Params["arguments"])); e != nil {
			return zero, e
		}
	}
	if !m.modern && m.session != "" {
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
		status := &mcpHTTPError{status: res.StatusCode}
		if m.modern {
			var reply RPC
			if json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&reply) == nil && reply.Version == "2.0" &&
				(len(reply.ID) == 0 || string(reply.ID) == "null" || string(reply.ID) == string(q.ID)) {
				status.rpc = reply.Error
			}
		}
		return zero, status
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

// Mark even a literal sentinel-shaped value as encoded so decoding is unambiguous.
func encodeMCPHeader(v string) string {
	encode := strings.TrimSpace(v) != v || strings.HasPrefix(v, "=?base64?")
	for _, c := range v {
		if c < 0x20 || c > 0x7e {
			encode = true
			break
		}
	}
	if !encode {
		return v
	}
	return "=?base64?" + base64.StdEncoding.EncodeToString([]byte(v)) + "?="
}

func (m *MCPClient) close() {
	if m.closed.Swap(true) {
		return
	}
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
	if m.peer != nil && m.cfg.VisualCanvas {
		timeout := m.visualListTimeout
		if timeout <= 0 {
			timeout = 15 * time.Second
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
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
			definition := obj(x)
			if m.modern && m.peer == nil && method == "tools/list" {
				h, err := compileMCPHeaders(definition["inputSchema"])
				if err != nil {
					fmt.Fprintln(os.Stderr, "MCP tool definition skipped:", err)
					continue
				}
				m.toolHeadersMu.Lock()
				if m.toolHeaders == nil {
					m.toolHeaders = map[string][]mcpHeaderParam{}
				}
				m.toolHeaders[str(definition["name"])] = h
				m.toolHeadersMu.Unlock()
			}
			out = append(out, definition)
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
		var cl *MCPClient
		var lease *visualMCPLease
		var e error
		if m.VisualCanvas && m.Transport == "stdio" {
			cl, lease, e = a.acquireVisualMCP(ctx, s, c, m)
		} else {
			cl, e = newMCP(ctx, m, s.Cwd)
		}
		if e != nil {
			a.emit(s.ID, "error", "MCP "+m.Name+": "+e.Error(), nil)
			continue
		}
		if lease == nil {
			clients = append(clients, cl)
		}
		tools, e := cl.list(ctx, "tools/list", "tools")
		if e != nil {
			if lease != nil {
				a.closeVisualMCP(visualKey{s.ID, m.Name})
			}
			a.emit(s.ID, "error", "MCP "+m.Name+": "+e.Error(), nil)
			continue
		}
		if e = a.requireVisualMCPCapability(s.ID, m.Name, lease, tools); e != nil {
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

var errMCPToolReported = errors.New("MCP tool reported error")
var errMCPToolTruncated = errors.New("MCP tool output truncated")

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
		return string(b[:256<<10]) + "\n[truncated]", errMCPToolTruncated
	}
	if r["isError"] == true {
		return string(b), errMCPToolReported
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
func (a *App) mcpOperation(ctx context.Context, p Obj) (result Obj, err error) {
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
	var scoped *Session
	restricted := false
	if id := str(p["id"]); id != "" {
		s, e := a.get(id)
		if e != nil {
			return nil, e
		}
		if !sessionMCPAllowed(c, s, *found) {
			return nil, policyError("POLICY_DENIED", "MCP server outside session scope")
		}
		scoped = s
		if allow, _ := identityRestrictions(c, s); allow != nil {
			restricted = true
		}
		cwd = s.Cwd
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	var scope toolContext
	if scoped != nil {
		scope = bindToolContext(scoped, c)
		if _, e := a.checkToolContext(ctx, scope); e != nil {
			return nil, e
		}
		defer func() {
			if _, e := a.checkToolContext(ctx, scope); e != nil {
				result = nil
				err = e
			}
		}()
	}
	var guiKey visualKey
	var guiLease *visualMCPLease
	if found.VisualCanvas && found.Transport == "stdio" {
		guiKey, guiLease, err = a.reserveGUIVisualMCP(*found)
		if err != nil {
			return nil, err
		}
		defer a.closeVisualMCP(guiKey)
	}
	m, e := newMCP(ctx, *found, cwd)
	if e != nil {
		return nil, e
	}
	defer m.close()
	if guiLease != nil {
		if e = a.attachGUIVisualMCP(guiKey, guiLease, m); e != nil {
			return nil, e
		}
	}
	op := str(p["operation"])
	switch op {
	case "inspect":
		out := Obj{"protocolVersion": m.version, "capabilities": m.capabilities}
		for _, pair := range [][3]string{{"tools", "tools/list", "tools"}, {"resources", "resources/list", "resources"}, {"resources", "resources/templates/list", "resourceTemplates"}, {"prompts", "prompts/list", "prompts"}} {
			if m.capabilities[pair[0]] == nil || restricted && pair[0] != "tools" {
				continue
			}
			xs, e := m.list(ctx, pair[1], pair[2])
			if e != nil {
				return nil, e
			}
			if pair[2] == "tools" {
				filtered := []Obj{}
				for _, d := range xs {
					if allowedMCPTool(*found, str(d["name"])) && (scoped == nil || sessionToolAllowed(c, scoped, mcpAlias(found.Name, str(d["name"])))) {
						filtered = append(filtered, d)
					}
				}
				xs = filtered
			}
			out[pair[2]] = xs
		}
		return out, nil
	case "tools/call":
		if !allowedMCPTool(*found, str(p["name"])) || scoped != nil && !sessionToolAllowed(c, scoped, mcpAlias(found.Name, str(p["name"]))) {
			return nil, errors.New("tool not allowlisted")
		}
		if m.modern && m.peer == nil {
			if _, err := m.list(ctx, "tools/list", "tools"); err != nil {
				return nil, err
			}
			m.toolHeadersMu.RLock()
			_, known := m.toolHeaders[str(p["name"])]
			m.toolHeadersMu.RUnlock()
			if !known {
				return nil, errors.New("tool unavailable or invalid")
			}
		}
		if scoped != nil {
			if _, e := a.checkToolContext(ctx, scope); e != nil {
				return nil, e
			}
		}
		if found.VisualCanvas {
			a.visualServerOperation(found.Name, "", true)
			defer a.visualServerOperation(found.Name, "", false)
		}
		return m.call(ctx, op, Obj{"name": str(p["name"]), "arguments": obj(p["arguments"])})
	case "resources/read":
		if m.capabilities["resources"] == nil || restricted {
			return nil, errors.New("resources unsupported")
		}
		return m.call(ctx, op, Obj{"uri": str(p["uri"])})
	case "prompts/get":
		if m.capabilities["prompts"] == nil || restricted {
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
