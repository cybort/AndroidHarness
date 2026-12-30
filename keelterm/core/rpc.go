package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

type RPC struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  Obj             `json:"params,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *RPCError) Error() string { return e.Message }

type Wire struct {
	mu sync.Mutex
	w  io.Writer
}

func (w *Wire) send(v any) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return json.NewEncoder(w.w).Encode(v)
}
func (w *Wire) reply(id json.RawMessage, v any, e error) {
	if len(id) == 0 {
		return
	}
	if e != nil {
		re, ok := e.(*RPCError)
		if !ok {
			re = &RPCError{-32000, e.Error()}
		}
		_ = w.send(RPC{Version: "2.0", ID: id, Error: re})
	} else {
		if v == nil {
			v = Obj{}
		}
		_ = w.send(RPC{Version: "2.0", ID: id, Result: v})
	}
}
func (w *Wire) notify(m string, p Obj) { _ = w.send(RPC{Version: "2.0", Method: m, Params: p}) }
func scan(r io.Reader, fn func(RPC)) {
	s := bufio.NewScanner(r)
	s.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for s.Scan() {
		var v RPC
		if e := json.Unmarshal(s.Bytes(), &v); e == nil {
			fn(v)
		}
	}
	if e := s.Err(); e != nil {
		fmt.Fprintln(os.Stderr, e)
	}
}

// A server reports malformed JSON-RPC rather than silently dropping it.
func scanRequests(r io.Reader, w *Wire, fn func(RPC)) {
	s := bufio.NewScanner(r)
	s.Buffer(make([]byte, 64<<10), 16<<20)
	for s.Scan() {
		line := s.Bytes()
		var v Obj
		if !json.Valid(line) {
			w.reply(json.RawMessage("null"), nil, &RPCError{-32700, "parse error"})
			continue
		}
		if json.Unmarshal(line, &v) != nil || v == nil || v["jsonrpc"] != "2.0" || str(v["method"]) == "" {
			w.reply(json.RawMessage("null"), nil, &RPCError{-32600, "invalid request"})
			continue
		}
		var q RPC
		if json.Unmarshal(line, &q) != nil {
			var id json.RawMessage
			if x, ok := v["id"]; ok {
				id, _ = json.Marshal(x)
			} else {
				continue
			}
			w.reply(id, nil, &RPCError{-32602, "invalid params"})
			continue
		}
		if len(q.ID) > 0 && string(q.ID) != "null" {
			var id any
			_ = json.Unmarshal(q.ID, &id)
			switch id.(type) {
			case string, float64:
			default:
				w.reply(json.RawMessage("null"), nil, &RPCError{-32600, "invalid request id"})
				continue
			}
		}
		fn(q)
	}
	if e := s.Err(); e != nil {
		fmt.Fprintln(os.Stderr, e)
	}
}

type Peer struct {
	visualClose     func()
	visualReap      func()
	visualCloseOnce sync.Once
	stdin           io.WriteCloser
	wire            *Wire
	cmd             *exec.Cmd
	mu              sync.Mutex
	pending         map[string]chan RPC
	resultCapture   *acpResultCapture // guarded by mu; consumed in scanner order
	seq             atomic.Int64
	done            chan struct{}
	update          func(Obj)
	load            bool
	httpMCP         bool
	remoteID        string
	version         int
	states          chan Obj
}

func startPeer(agent Agent, cwd string, update func(Obj), permission func(Obj) Obj) (*Peer, error) {
	return startPeerMode(agent, cwd, update, permission, false)
}
func startPeerMode(agent Agent, cwd string, update func(Obj), permission func(Obj) Obj, visual bool) (*Peer, error) {
	cmd := exec.Command(agent.Command, agent.Args...)
	cmd.Dir = cwd
	cmd.Env = cleanEnv()
	cmd.Stderr = os.Stderr
	if visual {
		configureVisualPeer(cmd)
	}
	in, e := cmd.StdinPipe()
	if e != nil {
		return nil, e
	}
	out, e := cmd.StdoutPipe()
	if e != nil {
		return nil, e
	}
	if e = cmd.Start(); e != nil {
		return nil, e
	}
	var kill, reap func()
	if visual {
		kill, reap, e = bindVisualPeer(cmd)
		if e != nil {
			_ = in.Close()
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return nil, e
		}
	}
	p := &Peer{visualClose: kill, visualReap: reap, stdin: in, wire: &Wire{w: in}, cmd: cmd, pending: map[string]chan RPC{}, done: make(chan struct{}), update: update, states: make(chan Obj, 64)}
	go func() {
		scan(out, func(v RPC) {
			if v.Method != "" {
				if v.Method == "session/update" {
					p.mu.Lock()
					if p.resultCapture != nil {
						p.resultCapture.update(v.Params)
					}
					p.mu.Unlock()
					u := obj(v.Params["update"])
					if str(u["sessionUpdate"]) == "state_update" {
						select {
						case p.states <- Obj{"sessionId": v.Params["sessionId"], "update": u}:
						default:
							select {
							case <-p.states:
							default:
							}
							select {
							case p.states <- Obj{"sessionId": v.Params["sessionId"], "update": u}:
							default:
							}
						}
					}
					p.update(v.Params)
				} else if v.Method == "session/request_permission" {
					go func(q RPC) { p.wire.reply(q.ID, permission(q.Params), nil) }(v)
				} else {
					p.wire.reply(v.ID, nil, &RPCError{-32601, "client method not supported"})
				}
				return
			}
			p.mu.Lock()
			ch := p.pending[string(v.ID)]
			if p.resultCapture != nil {
				p.resultCapture.reply(v)
			}
			p.mu.Unlock()
			if ch != nil {
				select {
				case ch <- v:
				default:
				}
			}
		})
		// Loss of the visual MCP output pipe means the trusted child's
		// transport is unusable. Kill its group while the leader is still
		// unreaped (POSIX may recycle a numeric process-group ID afterward),
		// including descendants that closed or redirected their stdout.
		if p.visualClose != nil {
			p.close()
		}
		_ = cmd.Wait()
		if p.visualReap != nil {
			p.visualReap()
		}
		close(p.done)
	}()
	return p, nil
}
func (p *Peer) sendRequest(ctx context.Context, q RPC) error {
	if p.visualClose == nil {
		return p.wire.send(q)
	}
	if e := ctx.Err(); e != nil {
		p.close()
		return e
	}
	sent := make(chan error, 1)
	go func() { sent <- p.wire.send(q) }()
	select {
	case e := <-sent:
		return e
	case <-p.done:
		return errors.New("MCP process exited")
	case <-ctx.Done():
		p.close()
		return ctx.Err()
	}
}

func (p *Peer) call(ctx context.Context, m string, params Obj) (Obj, error) {
	return p.callCapturing(ctx, m, params, nil)
}

func (p *Peer) callCapturing(ctx context.Context, m string, params Obj, capture *acpResultCapture) (Obj, error) {
	id := json.RawMessage(fmt.Sprint(p.seq.Add(1)))
	ch := make(chan RPC, 1)
	p.mu.Lock()
	if capture != nil && capture.disarmed {
		p.mu.Unlock()
		return nil, context.Canceled
	}
	p.pending[string(id)] = ch
	if capture != nil {
		capture.rpcID, capture.sessionID, capture.version = string(id), str(params["sessionId"]), p.version
		p.resultCapture = capture
	}
	p.mu.Unlock()
	defer func() { p.mu.Lock(); delete(p.pending, string(id)); p.mu.Unlock() }()
	if e := p.sendRequest(ctx, RPC{Version: "2.0", ID: id, Method: m, Params: params}); e != nil {
		return nil, e
	}
	select {
	case <-ctx.Done():
		if p.visualClose != nil && m != "server/discover" {
			p.close()
		}
		return nil, ctx.Err()
	case <-p.done:
		return nil, errors.New("ACP process exited")
	case v := <-ch:
		if v.Error != nil {
			return nil, v.Error
		}
		return obj(v.Result), nil
	}
}
func (p *Peer) close() {
	if p.visualClose == nil {
		_ = p.cmd.Process.Kill()
		return
	}
	p.visualCloseOnce.Do(func() {
		// Terminate the group/job before closing the write pipe so a
		// blocked write cannot prevent cleanup of an inherited read end.
		select {
		case <-p.done:
		default:
			p.visualClose()
		}
		_ = p.stdin.Close()
	})
}
func (a *App) remote(ctx context.Context, s *Session, prompt string) error {
	return a.remoteCapturing(ctx, s, prompt, nil)
}

func (a *App) remoteCapturing(ctx context.Context, s *Session, prompt string, capture *acpResultCapture) error {
	c := a.config()
	restrictions, valid := identityRestrictions(c, s)
	if !valid || restrictions != nil {
		return policyError("SANDBOX_UNAVAILABLE", "external ACP cannot enforce the selected identity tool restrictions")
	}
	if !c.Sandbox.TrustedPeers {
		return policyError("SANDBOX_UNAVAILABLE", "external ACP peer is a trusted host process; enable trusted peers explicitly")
	}
	var agent Agent
	for _, x := range c.Agents {
		if x.Name == s.Agent {
			agent = x
		}
	}
	if agent.Command == "" {
		return errors.New("agent removed")
	}
	a.mu.Lock()
	p := a.peers[s.ID]
	a.mu.Unlock()
	if p != nil {
		select {
		case <-p.done:
			p = nil
		default:
		}
	}
	if p == nil {
		var e error
		var bound atomic.Value
		bound.Store(s.RemoteID)
		p, e = startPeer(agent, s.Cwd, func(v Obj) {
			if id := bound.Load().(string); id == "" || str(v["sessionId"]) != id {
				return
			}
			u := obj(v["update"])
			k := str(u["sessionUpdate"])
			if k == "agent_message_chunk" {
				a.emit(s.ID, "assistant_chunk", str(obj(u["content"])["text"]), Obj{"messageId": u["messageId"], "remoteSessionId": v["sessionId"]})
			} else if k == "agent_message" {
				var text string
				for _, b := range arr(u["content"]) {
					text += str(obj(b)["text"])
				}
				a.emit(s.ID, "assistant", text, Obj{"messageId": u["messageId"], "remoteSessionId": v["sessionId"]})
			} else if k != "user_message_chunk" && k != "user_message" {
				a.emit(s.ID, "acp_update", k, u)
			}
		}, func(v Obj) Obj {
			if id := bound.Load().(string); id == "" || str(v["sessionId"]) != id {
				return Obj{"outcome": Obj{"outcome": "cancelled"}}
			}
			return a.permission(s.ID, v)
		})
		if e != nil {
			return e
		}
		ready := false
		defer func() {
			if !ready {
				p.close()
			}
		}()
		initCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		version := agent.ProtocolVersion
		if version != 2 {
			version = 1
		}
		info := Obj{"name": "keelterm", "version": "0.5.3-preview"}
		paramsInit := Obj{"protocolVersion": version, "clientCapabilities": Obj{}, "clientInfo": info}
		if version == 2 {
			paramsInit = Obj{"protocolVersion": 2, "capabilities": Obj{}, "info": info}
		}
		r, e := p.call(initCtx, "initialize", paramsInit)
		if e != nil {
			return e
		}
		if r["protocolVersion"] != float64(1) && !(version == 2 && r["protocolVersion"] == float64(2)) {
			return errors.New("unsupported ACP version")
		}
		p.version = int(r["protocolVersion"].(float64))
		cap := obj(r["agentCapabilities"])
		p.load, _ = cap["loadSession"].(bool)
		if p.version == 2 {
			p.load = obj(r["capabilities"])["session"] != nil
			if !p.load {
				return errors.New("ACP v2 agent lacks session support")
			}
		}
		mcp := []Obj{}
		if agent.MCP && a.embedded {
			a.mu.Lock()
			origin := a.origin
			a.mu.Unlock()
			if origin == "" || c.MCPToken == "" {
				return errors.New("embedded local MCP HTTP is disabled")
			}
			if p.version == 1 && obj(cap["mcpCapabilities"])["http"] == false {
				return errors.New("agent does not support HTTP MCP")
			}
			if p.version == 1 && obj(cap["mcpCapabilities"])["http"] != true {
				return errors.New("agent does not advertise HTTP MCP")
			}
			if p.version == 2 && obj(obj(obj(r["capabilities"])["session"])["mcp"])["http"] == nil {
				return errors.New("agent does not advertise HTTP MCP")
			}
			mcp = append(mcp, Obj{"name": "keelterm-local", "type": "http", "url": origin + "/mcp", "headers": []Obj{{"name": "Authorization", "value": "Bearer " + c.MCPToken}}})
		} else if agent.MCP {
			exe, e := os.Executable()
			if e != nil {
				return e
			}
			exe, e = filepath.Abs(exe)
			if e != nil {
				return e
			}
			mcp = append(mcp, Obj{"name": "keelterm-local", "command": exe, "args": []string{"--data", a.dir, "mcp"}, "env": []Obj{}})
		}
		params := Obj{"cwd": s.Cwd, "mcpServers": mcp}
		if s.RemoteID != "" {
			if !p.load {
				return errors.New("remote agent does not support session/load; create a new session")
			}
			params["sessionId"] = s.RemoteID
			method := "session/load"
			if p.version == 2 {
				method = "session/resume"
			}
			_, e = p.call(initCtx, method, params)
			p.remoteID = s.RemoteID
		} else {
			r, e = p.call(initCtx, "session/new", params)
			p.remoteID = str(r["sessionId"])
		}
		if e != nil {
			return e
		}
		if p.remoteID == "" {
			return errors.New("empty remote session id")
		}
		bound.Store(p.remoteID)
		a.mu.Lock()
		a.peers[s.ID] = p
		a.sessions[s.ID].RemoteID = p.remoteID
		_ = a.persist()
		a.mu.Unlock()
		ready = true
	}
	if capture != nil {
		defer func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			capture.finish()
			if p.resultCapture == capture {
				p.resultCapture = nil
			}
		}()
	}
	text := prompt
	if st := skillText(c, s.Skills); st != "" {
		text += "\n\n" + st
	}
	if p.version == 2 {
		return p.promptV2(ctx, text, capture)
	} // v1 prompt remains pending until stop reason; cancel explicitly then wait briefly.
	done := make(chan error, 1)
	go func() {
		response, e := p.callCapturing(context.Background(), "session/prompt", Obj{"sessionId": p.remoteID, "prompt": []Obj{{"type": "text", "text": text}}}, capture)
		if e == nil {
			e = peerStopError(response)
		}
		done <- e
	}()
	select {
	case e := <-done:
		return e
	case <-ctx.Done():
		p.wire.notify("session/cancel", Obj{"sessionId": p.remoteID})
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			p.close()
		}
		return ctx.Err()
	}
}
func (a *App) serveACP(r io.Reader, w io.Writer) {
	wire := &Wire{w: w}
	initialized := false
	version := 1
	v2 := newACP2(a, wire)
	var turns sync.WaitGroup
	owned := map[string]bool{}
	owner := uid()
	scanRequests(r, wire, func(q RPC) {
		if q.Method == "" {
			return
		}
		p := q.Params
		sid := str(p["sessionId"])
		if q.Method != "initialize" && !initialized {
			wire.reply(q.ID, nil, &RPCError{-32000, "initialize first"})
			return
		}
		if initialized && version == 2 {
			v2.handle(q)
			return
		}
		switch q.Method {
		case "initialize":
			if initialized {
				wire.reply(q.ID, nil, &RPCError{-32600, "already initialized"})
				return
			}
			if _, ok := p["protocolVersion"].(float64); !ok {
				wire.reply(q.ID, nil, &RPCError{-32602, "protocolVersion required"})
				return
			}
			if p["protocolVersion"] == float64(2) {
				version = 2
				initialized = true
				v2.initialize(q)
				return
			}
			initialized = true
			wire.reply(q.ID, Obj{"protocolVersion": 1, "agentCapabilities": Obj{"loadSession": true, "promptCapabilities": Obj{}, "mcpCapabilities": Obj{"http": true}}, "agentInfo": Obj{"name": "keelterm", "version": "0.5.3-preview"}, "authMethods": []Obj{}}, nil)
		case "session/new":
			if !filepath.IsAbs(str(p["cwd"])) {
				wire.reply(q.ID, nil, &RPCError{-32602, "absolute cwd required"})
				return
			}
			if _, ok := p["mcpServers"].([]any); !ok {
				wire.reply(q.ID, nil, &RPCError{-32602, "mcpServers array required"})
				return
			}
			names, e := a.approveInbound(p["mcpServers"])
			if e != nil {
				wire.reply(q.ID, nil, &RPCError{-32602, e.Error()})
				return
			}
			s, e := a.create(str(p["cwd"]), "local", "ACP session", nil)
			if e != nil {
				wire.reply(q.ID, nil, e)
				return
			}
			if e = a.claimACPSession(s.ID, owner, names); e != nil {
				wire.reply(q.ID, nil, e)
				return
			}
			owned[s.ID] = true
			wire.reply(q.ID, Obj{"sessionId": s.ID}, nil)
		case "session/load":
			if !filepath.IsAbs(str(p["cwd"])) {
				wire.reply(q.ID, nil, &RPCError{-32602, "absolute cwd required"})
				return
			}
			names, e := a.approveInbound(p["mcpServers"])
			if e != nil {
				wire.reply(q.ID, nil, &RPCError{-32602, e.Error()})
				return
			}
			s, e := a.get(sid)
			if e == nil && !sameWorkspace(str(p["cwd"]), s.Cwd) {
				e = &RPCError{-32602, "workspace mismatch"}
			}
			if e == nil {
				e = a.claimACPSession(sid, owner, names)
			}
			if e == nil {
				owned[sid] = true
				for _, ev := range s.Events {
					if ev.Kind == "user" || ev.Kind == "assistant" || ev.Kind == "assistant_chunk" {
						k := "agent_message_chunk"
						if ev.Kind == "user" {
							k = "user_message_chunk"
						}
						wire.notify("session/update", Obj{"sessionId": sid, "update": Obj{"sessionUpdate": k, "content": Obj{"type": "text", "text": ev.Text}}})
					}
				}
			}
			wire.reply(q.ID, Obj{}, e)
		case "session/prompt":
			if !owned[sid] {
				wire.reply(q.ID, nil, &RPCError{-32002, "unknown or unattached session"})
				return
			}
			text, e := promptText(p)
			if e != nil {
				wire.reply(q.ID, nil, &RPCError{-32602, e.Error()})
				return
			}
			ctx, e := a.beginACPSession(sid, owner)
			if e != nil {
				wire.reply(q.ID, nil, e)
				return
			}
			a.mu.Lock()
			a.listeners[sid] = func(ev Event) {
				u := Obj{}
				switch ev.Kind {
				case "assistant", "assistant_chunk":
					u = Obj{"sessionUpdate": "agent_message_chunk", "content": Obj{"type": "text", "text": ev.Text}}
				case "tool_start":
					u = Obj{"sessionUpdate": "tool_call", "toolCallId": ev.Data["id"], "title": ev.Text, "kind": "execute", "status": "in_progress", "rawInput": ev.Data["arguments"]}
				case "tool_end":
					status := "completed"
					if ev.Data["error"] == true {
						status = "failed"
					}
					u = Obj{"sessionUpdate": "tool_call_update", "toolCallId": ev.Data["id"], "status": status, "rawOutput": ev.Text}
				default:
					return
				}
				wire.notify("session/update", Obj{"sessionId": sid, "update": u})
			}
			a.mu.Unlock()
			turns.Add(1)
			go func() {
				defer turns.Done()
				e := a.run(ctx, sid, text)
				stop := "end_turn"
				if e == errTokenLimit {
					stop = "max_tokens"
					e = nil
				}
				if ctx.Err() != nil {
					stop = "cancelled"
					e = nil
				}
				a.mu.Lock()
				delete(a.listeners, sid)
				a.mu.Unlock()
				a.end(sid)
				wire.reply(q.ID, Obj{"stopReason": stop}, e)
			}()
		case "session/cancel":
			if !owned[sid] {
				wire.reply(q.ID, nil, &RPCError{-32002, "unknown or unattached session"})
				return
			}
			a.cancel(sid)
			wire.reply(q.ID, Obj{}, nil)
		default:
			wire.reply(q.ID, nil, &RPCError{-32601, "method not found"})
		}
	})
	for id := range owned {
		a.cancel(id)
	}
	turns.Wait()
	for id := range owned {
		a.releaseACPSession(id, owner)
	}
	v2.shutdown()
}
