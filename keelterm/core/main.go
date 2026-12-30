package main

import (
	"context"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"keelterm/collab"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed web/*
var assets embed.FS

func main() {
	dir, _ := os.UserConfigDir()
	if dir == "" {
		dir = "."
	}
	data := flag.String("data", filepath.Join(dir, "keelterm"), "data directory")
	port := flag.Int("port", 8765, "loopback GUI port")
	noOpen := flag.Bool("no-open", false, "do not open browser")
	flag.Parse()
	mode := "gui"
	if flag.NArg() > 0 {
		mode = flag.Arg(0)
	}
	d, e := filepath.Abs(*data)
	if e != nil {
		fatal(e)
	}
	store := "sessions.json"
	if mode == "acp" {
		store = "acp-sessions.json"
	} else if mode == "mcp" {
		store = "mcp-sessions.json"
	}
	a, e := newApp(d, store)
	if e != nil {
		fatal(e)
	}
	switch mode {
	case "acp":
		a.serveACP(os.Stdin, os.Stdout)
	case "mcp":
		a.serveMCP(os.Stdin, os.Stdout)
	case "gui":
		if e = a.serveGUI(*port, *noOpen); e != nil {
			fatal(e)
		}
	default:
		fatal(errors.New("mode must be gui, acp or mcp"))
	}
}
func fatal(e error) { fmt.Fprintln(os.Stderr, e); os.Exit(1) }
func (a *App) mcpConfig() (Config, error) {
	var c Config
	b, e := os.ReadFile(filepath.Join(a.dir, "config.json"))
	if e != nil {
		return c, e
	}
	e = json.Unmarshal(b, &c)
	if e == nil {
		e = validateConfig(c)
	}
	return c, e
}
func (a *App) mcp(ctx context.Context, q RPC) (any, error) {
	c, e := a.mcpConfig()
	if e != nil {
		return nil, e
	}
	switch q.Method {
	case "initialize":
		version := str(q.Params["protocolVersion"])
		if version != "2025-03-26" && version != "2025-06-18" && version != "2025-11-25" {
			version = "2025-11-25"
		}
		return Obj{"protocolVersion": version, "capabilities": Obj{"tools": Obj{"listChanged": false}}, "serverInfo": Obj{"name": "keelterm-local", "version": "0.5.3-preview"}}, nil
	case "ping":
		return Obj{}, nil
	case "tools/list":
		return Obj{"tools": toolDefs(c, "mcp")}, nil
	case "tools/call":
		name := str(q.Params["name"])
		args := obj(q.Params["arguments"])
		out, e := execTool(ctx, c, name, args, a.dir, "mcp")
		a.auditCall("", name, "mcp", toolBackend(c, name), args, c, e)
		if e != nil {
			out += "\nError: " + e.Error()
		}
		return Obj{"content": []Obj{{"type": "text", "text": out}}, "isError": e != nil}, nil
	default:
		return nil, &RPCError{-32601, "method not found"}
	}
}
func (a *App) serveMCP(r io.Reader, w io.Writer) {
	wire := &Wire{w: w}
	var mu sync.Mutex
	pending := map[string]context.CancelFunc{}
	var wg sync.WaitGroup
	scanRequests(r, wire, func(q RPC) {
		if q.Method == "notifications/cancelled" {
			id, _ := json.Marshal(q.Params["requestId"])
			mu.Lock()
			if cancel := pending[string(id)]; cancel != nil {
				cancel()
			}
			mu.Unlock()
			return
		}
		if len(q.ID) == 0 {
			return
		}
		if q.Method == "initialize" || q.Method == "ping" || q.Method == "tools/list" {
			v, e := a.mcp(context.Background(), q)
			wire.reply(q.ID, v, e)
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		id := string(q.ID)
		mu.Lock()
		if pending[id] != nil {
			mu.Unlock()
			cancel()
			wire.reply(q.ID, nil, &RPCError{-32600, "duplicate active request id"})
			return
		}
		pending[id] = cancel
		mu.Unlock()
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer cancel()
			v, e := a.mcp(ctx, q)
			wire.reply(q.ID, v, e)
			mu.Lock()
			delete(pending, id)
			mu.Unlock()
		}()
	})
	wg.Wait()
}
func write(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter, e error) {
	status := http.StatusBadRequest
	if errors.Is(e, errStaleConfig) {
		status = http.StatusConflict
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	write(w, Obj{"error": e.Error()})
}
func readBody(w http.ResponseWriter, r *http.Request, v any) error {
	return json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(v)
}

func sortSessionList(list []Obj) {
	updated := make(map[string]time.Time, len(list))
	for _, session := range list {
		updated[str(session["id"])], _ = time.Parse(time.RFC3339Nano, str(session["updated"]))
	}
	sort.Slice(list, func(i, j int) bool {
		left, right := str(list[i]["id"]), str(list[j]["id"])
		if updated[left].Equal(updated[right]) {
			return left < right
		}
		return updated[left].After(updated[right])
	})
}

func (a *App) serveGUI(port int, noOpen bool) error {
	return a.serveGUIContext(context.Background(), port, noOpen, nil)
}
func (a *App) serveGUIContext(ctx context.Context, port int, noOpen bool, ready func(string)) error {
	ln, e := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if e != nil {
		return e
	}
	host := ln.Addr().String()
	origin := "http://" + host
	a.mu.Lock()
	a.origin = origin
	a.mu.Unlock()
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host {
			http.Error(w, "invalid host", 403)
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		path := strings.TrimPrefix(r.URL.Path, "/")
		if path == "" {
			path = "index.html"
		}
		b, e := assets.ReadFile("web/" + path)
		if e != nil {
			http.NotFound(w, r)
			return
		}
		switch filepath.Ext(path) {
		case ".html":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
		case ".js":
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		case ".css":
			w.Header().Set("Content-Type", "text/css; charset=utf-8")
		}
		_, _ = w.Write(b)
	})
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host || (r.Header.Get("Origin") != "" && r.Header.Get("Origin") != origin) || r.Header.Get("Authorization") != "Bearer "+a.token {
			http.Error(w, "unauthorized", 403)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != "GET" && r.Method != "POST" {
			http.Error(w, "method not allowed", 405)
			return
		}
		path := strings.TrimPrefix(r.URL.Path, "/api/")
		if r.Method == "GET" {
			switch path {
			case "collaboration/scopes":
				write(w, a.collabScopeList())
			case "collaboration/rooms":
				v, e := a.roomList()
				if e != nil {
					fail(w, e)
					return
				}
				write(w, v)
			case "collaboration/view":
				after, e := strconv.ParseUint(r.URL.Query().Get("after"), 10, 64)
				if e != nil && r.URL.Query().Get("after") != "" {
					fail(w, e)
					return
				}
				v, e := a.roomView(r.URL.Query().Get("room"), r.URL.Query().Get("session"), after)
				if e != nil {
					fail(w, e)
					return
				}
				write(w, v)
			case "terminal/output":
				a.terminalOutput(w, r)
			case "events":
				a.eventsHTTP(w, r)
			case "state":
				a.mu.Lock()
				list := []Obj{}
				for _, s := range a.sessions {
					ws, identity := workspaceIdentity(s)
					name := identity
					if s.Profile != nil {
						name = s.Profile.Identity.Name
					}
					var notices []string
					for _, job := range s.Schedules {
						if job.Notice != "" {
							notices = append(notices, job.Notice)
						}
					}
					list = append(list, Obj{"scheduleNotices": notices, "id": s.ID, "title": s.Title, "agent": s.Agent, "identityId": identity, "identityName": name, "workspaceId": ws, "updated": s.Updated, "busy": s.Busy})
				}
				pending := a.savePending
				predictionsEnabled := !a.predictionsOff
				a.mu.Unlock()
				sortSessionList(list)
				c := a.config()
				write(w, Obj{"savePending": pending, "sessions": list, "predictionsEnabled": predictionsEnabled, "config": c, "skills": skills(c), "tools": append(toolDefs(c, "gui"), a.extraToolDefs(c)...), "dataDir": a.dir, "storage": a.db.kind(), "mcpUrl": origin + "/mcp", "permissions": a.permissionList(), "grants": a.grantList(), "sandboxAudit": a.auditList(), "executionBackends": a.backendStatus()})
			case "session":
				s, e := a.get(r.URL.Query().Get("id"))
				if e != nil {
					fail(w, e)
					return
				}
				write(w, struct {
					*Session
					Replies       []string `json:"replies,omitempty"`
					VisualServers []string `json:"visualServers,omitempty"`
				}{s, a.repliesFor(s), a.visualSessionServers(s.ID)})
			default:
				http.NotFound(w, r)
			}
			return
		}
		if path == "tools/import" {
			var req struct {
				Tool   Tool   `json:"tool"`
				Module string `json:"moduleBase64"`
			}
			r.Body = http.MaxBytesReader(w, r.Body, 12<<20)
			dec := json.NewDecoder(r.Body)
			dec.DisallowUnknownFields()
			if e := dec.Decode(&req); e != nil {
				fail(w, e)
				return
			}
			b, e := base64.StdEncoding.DecodeString(req.Module)
			if e != nil {
				fail(w, e)
				return
			}
			if e = a.importModule(req.Tool, b); e != nil {
				fail(w, e)
				return
			}
			write(w, Obj{"ok": true})
			return
		}
		if path == "config" {
			var c Config
			if e := readBody(w, r, &c); e != nil {
				fail(w, e)
				return
			}
			if e := a.saveConfig(c); e != nil {
				fail(w, e)
				return
			}
			write(w, Obj{"ok": true})
			return
		}
		var p Obj
		if e := readBody(w, r, &p); e != nil {
			fail(w, e)
			return
		}
		id := str(p["id"])
		switch path {
		case "predictions":
			enabled, ok := p["enabled"].(bool)
			if !ok {
				fail(w, errors.New("enabled must be a boolean"))
				return
			}
			if e := a.setPredictionsEnabled(enabled); e != nil {
				fail(w, e)
				return
			}
			write(w, Obj{"enabled": enabled})
		case "schedule":
			hasProbe := false
			for k, v := range obj(p["spec"]) {
				if strings.EqualFold(k, "probe") && v != nil {
					hasProbe = true
				}
			}
			if str(p["action"]) == "create" && hasProbe && p["approveProbe"] != true {
				fail(w, errProbeDenied)
				return
			}
			v, e := a.scheduleAction(id, str(p["action"]), str(p["job"]), obj(p["spec"]))
			if e != nil {
				fail(w, e)
				return
			}
			write(w, v)
		case "collaboration/archive":
			if e := a.archiveRoom(str(p["room"])); e != nil {
				fail(w, e)
				return
			}
			write(w, Obj{"ok": true})
		case "collaboration/pause":
			paused, ok := p["paused"].(bool)
			if !ok {
				fail(w, errors.New("paused boolean required"))
				return
			}
			if e := a.setRoomPaused(str(p["room"]), paused); e != nil {
				fail(w, e)
				return
			}
			write(w, Obj{"ok": true})
		case "collaboration/scope/issue":
			v, e := a.issueCollabScope(str(p["room"]), str(p["session"]), str(p["protocol"]), str(p["target"]), p["immediate"] == true)
			if e != nil {
				fail(w, e)
				return
			}
			write(w, v)
		case "collaboration/scope/revoke":
			if e := a.revokeCollabScope(id); e != nil {
				fail(w, e)
				return
			}
			write(w, Obj{"ok": true})
		case "collaboration/create":
			b, _ := json.Marshal(p)
			var d collab.Definition
			if e := json.Unmarshal(b, &d); e != nil {
				fail(w, e)
				return
			}
			if e := a.createRoom(d); e != nil {
				fail(w, e)
				return
			}
			write(w, Obj{"ok": true})
		case "collaboration/operation":
			b, _ := json.Marshal(p["operation"])
			var o collab.Operation
			if e := json.Unmarshal(b, &o); e != nil {
				fail(w, e)
				return
			}
			v, e := a.roomOperation(str(p["room"]), str(p["session"]), o)
			if e != nil {
				fail(w, e)
				return
			}
			write(w, v)
		case "visual/release":
			if e := a.releaseVisualSession(id); e != nil {
				fail(w, e)
				return
			}
			write(w, Obj{"ok": true})
		case "mcp/operation":
			v, e := a.mcpOperation(r.Context(), p)
			if e != nil {
				fail(w, e)
				return
			}
			write(w, v)
		case "terminal/start", "terminal/input", "terminal/resize", "terminal/close":
			v, e := a.terminalAction(path, p)
			if e != nil {
				fail(w, e)
				return
			}
			write(w, v)
		case "tools/register":
			b, _ := json.Marshal(p)
			var t Tool
			if e := json.Unmarshal(b, &t); e != nil {
				fail(w, e)
				return
			}
			if e := a.registerTool(t); e != nil {
				fail(w, e)
				return
			}
			write(w, Obj{"ok": true})
		case "tools/access":
			var req ToolAccess
			b, _ := json.Marshal(p)
			if e := json.Unmarshal(b, &req); e != nil {
				fail(w, e)
				return
			}
			if e := a.setToolAccess(req); e != nil {
				fail(w, e)
				return
			}
			write(w, Obj{"ok": true})
		case "new":
			names := []string{}
			for _, v := range arr(p["skills"]) {
				names = append(names, str(v))
			}
			s, e := a.createProfile(str(p["cwd"]), str(p["agent"]), str(p["title"]), names, str(p["identityId"]), str(p["workspaceId"]), str(p["instructions"]))
			if e != nil {
				fail(w, e)
				return
			}
			write(w, s)
		case "prompt":
			prompt := str(p["prompt"])
			if strings.TrimSpace(prompt) == "" {
				fail(w, errors.New("empty prompt"))
				return
			}
			if e := a.startPrompt(id, prompt, p["predictReplies"] == true); e != nil {
				fail(w, e)
				return
			}
			write(w, Obj{"ok": true})
		case "retry-save":
			a.mu.Lock()
			var err error
			if a.savePending {
				err = a.persist()
			}
			a.mu.Unlock()
			if err != nil {
				fail(w, err)
				return
			}
			write(w, Obj{"ok": true})
		case "sandbox/probe":
			write(w, Obj{"status": probeLinuxLaunch(r.Context())})
		case "grants/revoke":
			if e := a.revokeGrant(id); e != nil {
				fail(w, e)
				return
			}
			write(w, Obj{"ok": true})
		case "session/takeover":
			s, e := a.takeoverSession(id, str(p["identityId"]))
			if e != nil {
				fail(w, e)
				return
			}
			write(w, s)
		case "session/fork":
			s, e := a.forkSession(id, str(p["identityId"]))
			if e != nil {
				fail(w, e)
				return
			}
			write(w, s)
		case "permission":
			if e := a.answerPermission(id, str(p["optionId"])); e != nil {
				fail(w, e)
				return
			}
			write(w, Obj{"ok": true})
		case "cancel":
			a.cancel(id)
			write(w, Obj{"ok": true})
		case "rename":
			a.mu.Lock()
			s := a.sessions[id]
			var e error
			if s != nil && strings.TrimSpace(str(p["title"])) != "" {
				oldTitle := s.Title
				s.Title = str(p["title"])
				if e = a.persist(); e != nil {
					s.Title = oldTitle
				}
			} else {
				e = errors.New("unknown session or empty title")
			}
			a.mu.Unlock()
			if e != nil {
				fail(w, e)
				return
			}
			write(w, Obj{"ok": true})
		case "delete":
			a.mu.Lock()
			s := a.sessions[id]
			var e error
			if s == nil || s.Busy {
				e = errors.New("unknown or busy session")
			} else {
				delete(a.sessions, id)
				if e = a.persist(); e != nil {
					a.sessions[id] = s
				} else {
					s.clearPrediction()
					a.clearVisualSessionLocked(id)
					a.clearVisualMCPSessionLocked(id)
					if peer := a.peers[id]; peer != nil {
						peer.close()
						delete(a.peers, id)
					}
					if run := a.scheduleActive; run != nil && run.sid == id {
						run.cancel()
					}
					a.closeTerminals(id)
				}
			}
			a.mu.Unlock()
			if e != nil {
				fail(w, e)
				return
			}
			write(w, Obj{"ok": true})
		case "tool":
			s, e := a.get(id)
			if e != nil {
				fail(w, e)
				return
			}
			ctx, e := a.begin(id)
			if e != nil {
				fail(w, e)
				return
			}
			go func() {
				defer a.end(id)
				name := str(p["name"])
				c := a.config()
				backend := toolBackend(c, name)
				a.emit(id, "tool_start", name, Obj{"arguments": p["arguments"], "backend": backend})
				var out string
				var e error
				if !sessionToolAllowed(c, s, name) {
					e = policyError("POLICY_DENIED", "identity or workspace does not permit this tool")
				} else if isSandboxBuiltin(name) {
					out, e = a.invokeSandbox(ctx, s, c, name, obj(p["arguments"]), "gui")
				} else {
					var callCtx context.Context
					callCtx, e = a.prepareSnapshot(ctx, s, c, name, "gui")
					if e == nil {
						if ctx.Err() != nil {
							e = ctx.Err()
						} else if policyDigest(a.config()) != policyDigest(c) {
							e = policyError("POLICY_DENIED", "tool policy changed")
						} else {
							out, e = execTool(callCtx, c, name, obj(p["arguments"]), s.Cwd, "gui")
						}
					}
				}
				if e != nil {
					out += "\nError: " + e.Error()
				}
				a.auditCall(id, name, "gui", backend, obj(p["arguments"]), c, e)
				a.emit(id, "tool_end", out, Obj{"name": name, "error": e != nil, "backend": backend})
			}()
			write(w, Obj{"ok": true})
		default:
			http.NotFound(w, r)
		}
	})
	mux.HandleFunc("/collaboration/mcp", func(w http.ResponseWriter, r *http.Request) { a.collaborationProtocolHTTP(w, r, host, origin, "mcp") })
	mux.HandleFunc("/collaboration/a2a", func(w http.ResponseWriter, r *http.Request) { a.collaborationProtocolHTTP(w, r, host, origin, "a2a") })
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		c, e := a.mcpConfig()
		if e != nil {
			http.Error(w, "config error", 500)
			return
		}
		if r.Host != host || (r.Header.Get("Origin") != "" && r.Header.Get("Origin") != origin) || c.MCPToken == "" || r.Header.Get("Authorization") != "Bearer "+c.MCPToken {
			http.Error(w, "unauthorized", 403)
			return
		}
		if r.Method != "POST" {
			http.Error(w, "method not allowed", 405)
			return
		}
		var q RPC
		if e := readBody(w, r, &q); e != nil {
			fail(w, e)
			return
		}
		if len(q.ID) == 0 {
			w.WriteHeader(202)
			return
		}
		v, e := a.mcp(r.Context(), q)
		resp := RPC{Version: "2.0", ID: q.ID, Result: v}
		if e != nil {
			resp.Result = nil
			if re, ok := e.(*RPCError); ok {
				resp.Error = re
			} else {
				resp.Error = &RPCError{-32000, e.Error()}
			}
		}
		write(w, resp)
	})
	url := origin + "/#" + a.token
	if ready == nil {
		fmt.Fprintln(os.Stderr, "GUI:", url, "\nData:", a.dir)
	}
	if !noOpen {
		go openURL(url)
	}
	var handler http.Handler = mux
	var requests sync.WaitGroup
	var gate sync.Mutex
	accepting := true
	if a.embedded {
		// Close alone cancels connection contexts but does not wait for handlers.
		// Do not reopen the same store or change the JNI callback while an old
		// request can still launch a turn or use the provider.
		handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gate.Lock()
			if !accepting {
				gate.Unlock()
				http.Error(w, "core stopping", http.StatusServiceUnavailable)
				return
			}
			requests.Add(1)
			gate.Unlock()
			defer requests.Done()
			mux.ServeHTTP(w, r)
		})
	}
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	if ready != nil {
		ready(origin)
	}
	scheduleCtx, cancelSchedules := context.WithCancel(ctx)
	scheduleDone := make(chan struct{})
	go func() { defer close(scheduleDone); a.scheduleLoop(scheduleCtx) }()
	stop := make(chan struct{})
	cleanup := make(chan struct{})
	go func() {
		defer close(cleanup)
		select {
		case <-ctx.Done():
		case <-stop:
		}
		cancelSchedules()
		gate.Lock()
		accepting = false
		gate.Unlock()
		_ = srv.Close()
		cancelTurns := func() {
			a.clearVisualSessionLocked("")
			a.clearVisualMCPSessionLocked("")
			a.collabStopping = true
			for _, s := range a.sessions {
				s.clearPrediction()
			}
			a.collabPending = nil
			a.collabScopes = nil
			if a.collabWorkflow != nil {
				a.collabWorkflow.Cancel()
			}
			for _, cancel := range a.running {
				cancel()
			}
		}
		a.mu.Lock()
		cancelTurns()
		for _, p := range a.peers {
			p.close()
		}
		for _, t := range a.terminals {
			_ = t.p.Close()
		}
		a.mu.Unlock()
		requests.Wait()
		<-scheduleDone
		// A request admitted before shutdown may have begun its detached turn
		// after the first sweep. No further requests can begin one now.
		a.mu.Lock()
		cancelTurns()
		a.mu.Unlock()
	}()
	e = srv.Serve(ln)
	close(stop)
	<-cleanup
	if errors.Is(e, http.ErrServerClosed) {
		return nil
	}
	return e
}
func openURL(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	case "android":
		cmd = exec.Command("termux-open-url", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	_ = cmd.Start()
}
