package main

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"time"
)

// TabBridge's browser share is bound to the stdio child, not the model call.
// Keep only explicitly opted-in, protocol-enabled children between local
// turns. Never share one process/grant across sessions.
const visualMCPIdleTTL = 10 * time.Minute
const visualMCPMax = 4

type visualMCPLease struct {
	used           bool // an actual authorized tool call, not discovery alone
	scope          toolContext
	config         MCPConfig
	client         *MCPClient
	active         bool
	timer          *time.Timer
	idleGeneration uint64
}

func (a *App) closeVisualMCPLocked(key visualKey) {
	if l := a.visualMCP[key]; l != nil {
		if l.timer != nil {
			l.timer.Stop()
		}
		delete(a.visualMCP, key)
		a.dropVisualLocked(key)
		if l.client != nil {
			l.client.close()
		} // stdio-only; no network wait
	}
}

func (a *App) clearVisualMCPSessionLocked(sid string) {
	for k := range a.visualMCP {
		if sid == "" || k.session == sid {
			a.closeVisualMCPLocked(k)
		}
	}
}

func (a *App) closeVisualMCP(key visualKey) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.closeVisualMCPLocked(key)
}

func (m *MCPClient) visualAlive() bool {
	if m == nil || m.peer == nil || m.closed.Load() {
		return false
	}
	select {
	case <-m.peer.done:
		return false
	default:
		return true
	}
}

func visualMCPRequested(c Config, s *Session, m MCPConfig) bool {
	return m.VisualCanvas && m.Transport == "stdio" && allowedMCPTool(m, "browser_visual") && sessionToolAllowed(c, s, mcpAlias(m.Name, "browser_visual"))
}

// Acquire an existing exclusively session-owned process or reserve the slot
// before launch. Recheck policy after asynchronous initialization, because
// a concurrent revoke/cancel may have removed the reservation.
func (a *App) acquireVisualMCP(ctx context.Context, s *Session, c Config, m MCPConfig) (*MCPClient, *visualMCPLease, error) {
	key := visualKey{s.ID, m.Name}
	scope := bindToolContext(s, c)
	a.mu.Lock()
	if e := a.validateToolContextLocked(scope); e != nil {
		a.mu.Unlock()
		return nil, nil, e
	}
	if ctx.Err() != nil {
		a.mu.Unlock()
		return nil, nil, ctx.Err()
	}
	for k, l := range a.visualMCP {
		if l.client != nil && !l.client.visualAlive() {
			a.closeVisualMCPLocked(k)
		}
	}
	if old := a.visualMCP[key]; old != nil {
		if old.active {
			a.mu.Unlock()
			return nil, nil, errors.New("visual MCP client already in use by this session")
		}
		if reflect.DeepEqual(old.scope, scope) && reflect.DeepEqual(old.config, m) && old.client.visualAlive() {
			if old.timer != nil {
				old.timer.Stop()
				old.timer = nil
			}
			old.idleGeneration++
			old.active = true
			cl := old.client
			a.mu.Unlock()
			return cl, old, nil
		}
		a.closeVisualMCPLocked(key)
	}
	for k := range a.visualMCP {
		if k.server == m.Name {
			a.mu.Unlock()
			return nil, nil, errors.New("visual MCP server is owned by another session; release it or wait for idle expiry")
		}
	}
	if len(a.visualMCP) >= visualMCPMax {
		a.mu.Unlock()
		return nil, nil, errors.New("too many session-owned visual MCP clients; release an idle browser share")
	}
	if a.visualMCP == nil {
		a.visualMCP = make(map[visualKey]*visualMCPLease)
	}
	lease := &visualMCPLease{scope: scope, config: m, active: true}
	a.visualMCP[key] = lease
	a.mu.Unlock()
	cl, e := newMCP(ctx, m, s.Cwd)
	a.mu.Lock()
	defer a.mu.Unlock()
	if e != nil {
		if a.visualMCP[key] == lease {
			a.closeVisualMCPLocked(key)
		}
		return nil, nil, e
	}
	if a.visualMCP[key] != lease || ctx.Err() != nil || a.validateToolContextLocked(scope) != nil {
		cl.close()
		if a.visualMCP[key] == lease {
			a.closeVisualMCPLocked(key)
		}
		return nil, nil, errors.New("visual MCP session changed during startup")
	}
	lease.client = cl
	// Monitor natural child exit (no stale child/reference ever reused).
	go func() {
		<-cl.peer.done
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.visualMCP[key] == lease {
			a.closeVisualMCPLocked(key)
		}
	}()
	return cl, lease, nil
}

func (a *App) markVisualMCPUsed(sid string, m *MCPClient) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if l := a.visualMCP[visualKey{sid, m.cfg.Name}]; l != nil && l.client == m && l.active {
		l.used = true
	}
}

// A negotiated lease must still advertise canvas protocol on each tool-list
// discovery. Legacy or changed peers are closed, not silently retained.
func (a *App) requireVisualMCPCapability(sid, server string, lease *visualMCPLease, defs []Obj) error {
	if lease == nil {
		return nil
	}
	for _, d := range defs {
		if d["name"] == "browser_visual" && supportsCanvasV1(d["inputSchema"]) {
			return nil
		}
	}
	a.closeVisualMCP(visualKey{sid, server})
	return errors.New("visualCanvas needs TabBridge browser_visual canvas_protocol=1 support")
}

func (a *App) finishVisualMCP(scope toolContext, success bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for k, l := range a.visualMCP {
		if k.session != scope.SessionID || !reflect.DeepEqual(l.scope, scope) {
			continue
		}
		if !success || !l.used || !l.client.visualAlive() || a.validateToolContextLocked(scope) != nil {
			a.closeVisualMCPLocked(k)
			continue
		}
		l.active = false
		if l.timer != nil {
			l.timer.Stop()
		}
		l.idleGeneration++
		generation := l.idleGeneration
		lease := l
		key := k
		l.timer = time.AfterFunc(visualMCPIdleTTL, func() {
			a.mu.Lock()
			defer a.mu.Unlock()
			a.expireVisualMCPLocked(key, lease, generation)
		})
	}
}

// Only transport failures or explicit release terminate a session-owned
// client; a valid tool-level refusal does not silently revoke an unrelated
// share. No failure is ever replayed.
func (a *App) visualMCPCallFailure(key visualKey, m *MCPClient, err error) {
	if m.peer == nil {
		return
	}
	var rpc *RPCError
	if err != nil && !errors.As(err, &rpc) && !errors.Is(err, errMCPToolReported) && !errors.Is(err, errMCPToolTruncated) {
		a.closeVisualMCP(key)
	}
}

func (a *App) expireVisualMCPLocked(key visualKey, lease *visualMCPLease, generation uint64) {
	if a.visualMCP[key] == lease && !lease.active && lease.idleGeneration == generation {
		a.closeVisualMCPLocked(key)
	}
}

func (a *App) visualSessionServers(sid string) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	names := map[string]bool{}
	for k, l := range a.visualMCP {
		if k.session == sid && l.client.visualAlive() {
			names[k.server] = true
		}
	}
	for k, v := range a.visualFrames {
		if k.session == sid && time.Now().Before(v.expiry) {
			names[k.server] = true
		}
	}
	out := make([]string, 0, len(names))
	for k := range names {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Explicit authenticated operator release: no model call or implicit re-pair.
func (a *App) releaseVisualSession(sid string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if sid == "" || a.sessions[sid] == nil {
		return errors.New("unknown session")
	}
	had := false
	for k := range a.visualMCP {
		had = had || k.session == sid
	}
	for k := range a.visualFrames {
		had = had || k.session == sid
	}
	if had {
		if cancel := a.running[sid]; cancel != nil {
			cancel()
		}
	}
	a.clearVisualSessionLocked(sid)
	a.clearVisualMCPSessionLocked(sid)
	a.signal()
	return nil
}
