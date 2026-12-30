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
	retain         bool      // ownership and retention eligibility are separate
	lastUsed       time.Time // last completed actual authorized MCP call
	inTool         bool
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

func (a *App) visualMCPNowLocked() time.Time {
	if a.nowVisualMCP != nil {
		return a.nowVisualMCP()
	}
	return time.Now()
}
func (a *App) visualMCPExpiredLocked(l *visualMCPLease) bool {
	return !l.inTool && !l.lastUsed.IsZero() && !a.visualMCPNowLocked().Before(l.lastUsed.Add(visualMCPIdleTTL))
}
func (a *App) armVisualMCPIdleLocked(key visualKey, l *visualMCPLease) {
	if l.timer != nil {
		l.timer.Stop()
		l.timer = nil
	}
	if l.lastUsed.IsZero() || l.inTool {
		return
	}
	l.idleGeneration++
	generation := l.idleGeneration
	delay := l.lastUsed.Add(visualMCPIdleTTL).Sub(a.visualMCPNowLocked())
	if delay <= 0 {
		a.closeVisualMCPLocked(key)
		return
	}
	l.timer = time.AfterFunc(delay, func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.expireVisualMCPLocked(key, l, generation)
	})
}

func (a *App) pruneVisualMCPLocked() {
	for k, l := range a.visualMCP {
		if l.client != nil && (!l.client.visualAlive() || a.visualMCPExpiredLocked(l)) {
			a.closeVisualMCPLocked(k)
		}
	}
}
func (a *App) reserveVisualMCPLocked(key visualKey, scope toolContext, m MCPConfig, retain bool) (*visualMCPLease, error) {
	for k := range a.visualMCP {
		if k.server == key.server {
			return nil, errors.New("visual MCP server is owned by another session or operator; release it or wait for idle expiry")
		}
	}
	if len(a.visualMCP) >= visualMCPMax {
		return nil, errors.New("too many visual MCP clients; release an idle browser share")
	}
	if a.visualMCP == nil {
		a.visualMCP = make(map[visualKey]*visualMCPLease)
	}
	l := &visualMCPLease{scope: scope, config: m, active: true, retain: retain}
	a.visualMCP[key] = l
	return l, nil
}

func (a *App) reserveGUIVisualMCP(m MCPConfig) (visualKey, *visualMCPLease, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	live := false
	for _, c := range a.cfg.MCPServers {
		if reflect.DeepEqual(c, m) && c.Enabled && mcpPolicyAllowed(a.cfg, c) {
			live = true
			break
		}
	}
	if !live {
		return visualKey{}, nil, errors.New("visual MCP configuration changed")
	}
	a.pruneVisualMCPLocked()
	key := visualKey{"gui:" + uid(), m.Name}
	l, e := a.reserveVisualMCPLocked(key, toolContext{}, m, false)
	return key, l, e
}
func (a *App) attachGUIVisualMCP(key visualKey, l *visualMCPLease, m *MCPClient) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.visualMCP[key] != l {
		m.close()
		return errors.New("visual MCP operator reservation revoked")
	}
	l.client = m
	return nil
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
	a.pruneVisualMCPLocked()
	retain := visualMCPRequested(c, s, m)
	if old := a.visualMCP[key]; old != nil {
		if old.active {
			a.mu.Unlock()
			return nil, nil, errors.New("visual MCP client already in use by this session")
		}
		if retain && old.retain && reflect.DeepEqual(old.scope, scope) && reflect.DeepEqual(old.config, m) && old.client.visualAlive() {
			// Discovery/model-only turns do not pause or renew idle time.
			old.active = true
			cl := old.client
			a.mu.Unlock()
			return cl, old, nil
		}
		a.closeVisualMCPLocked(key)
	}
	lease, e := a.reserveVisualMCPLocked(key, scope, m, retain)
	if e != nil {
		a.mu.Unlock()
		return nil, nil, e
	}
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

// Only an actual authorized tools/call suspends the idle deadline. Discovery,
// rejected local arguments and unrelated model inference never renew it.
func (a *App) beginVisualMCPUse(ctx context.Context, sid string, m *MCPClient) (func(), error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	key := visualKey{sid, m.cfg.Name}
	l := a.visualMCP[key]
	if l == nil {
		if m.closed.Load() {
			return nil, errors.New("visual MCP lease expired or closed; start a fresh authorized turn")
		}
		return func() {}, nil // ordinary MCP client
	}
	if l.client != m || !l.active || l.inTool || !m.visualAlive() || a.visualMCPExpiredLocked(l) {
		if l.client == m && (a.visualMCPExpiredLocked(l) || !m.visualAlive()) {
			a.closeVisualMCPLocked(key)
		}
		return nil, errors.New("visual MCP lease unavailable or expired; start a fresh authorized turn")
	}
	if e := a.validateToolContextLocked(l.scope); e != nil {
		return nil, e
	}
	l.idleGeneration++ // fence any already queued idle callback
	if l.timer != nil {
		l.timer.Stop()
		l.timer = nil
	}
	l.inTool = true
	return func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.visualMCP[key] != l || !l.inTool {
			return
		}
		l.inTool = false
		l.lastUsed = a.visualMCPNowLocked()
		a.armVisualMCPIdleLocked(key, l)
	}, nil
}

func (a *App) callOwnedVisualMCP(ctx context.Context, key visualKey, t importedTool, args Obj) (Obj, error) {
	finish, e := a.beginVisualMCPUse(ctx, key.session, t.client)
	if e != nil {
		return nil, e
	}
	defer finish()
	return t.client.call(ctx, "tools/call", Obj{"name": t.name, "arguments": args})
}

func (a *App) callOwnedMCPText(ctx context.Context, sid string, t importedTool, args Obj) (string, error) {
	finish, e := a.beginVisualMCPUse(ctx, sid, t.client)
	if e != nil {
		return "", e
	}
	defer finish()
	return t.call(ctx, args)
}

// A negotiated lease must still advertise canvas protocol on each tool-list
// discovery. Legacy or changed peers are closed, not silently retained.
func (a *App) requireVisualMCPCapability(sid, server string, lease *visualMCPLease, defs []Obj) error {
	if lease == nil || !lease.retain {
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
		if !success || !l.retain || l.lastUsed.IsZero() || !l.client.visualAlive() || a.validateToolContextLocked(scope) != nil || a.visualMCPExpiredLocked(l) {
			a.closeVisualMCPLocked(k)
			continue
		}
		l.active = false
		// The timer already runs from the last actual completed tool call,
		// even while a later text-only turn is active. Do not re-arm it here.
		if l.timer == nil {
			a.armVisualMCPIdleLocked(k, l)
		}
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
	if a.visualMCP[key] != lease || lease.inTool || lease.idleGeneration != generation {
		return
	}
	if a.visualMCPExpiredLocked(lease) {
		a.closeVisualMCPLocked(key)
		return
	}
	a.armVisualMCPIdleLocked(key, lease)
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
	for k := range a.visualPending {
		if k.session == sid {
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
	for k := range a.visualPending {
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
