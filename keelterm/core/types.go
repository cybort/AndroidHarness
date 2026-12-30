package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type Obj = map[string]any

func obj(v any) Obj {
	x, _ := v.(map[string]any)
	if x == nil {
		return Obj{}
	}
	return x
}
func str(v any) string { x, _ := v.(string); return x }
func arr(v any) []any  { x, _ := v.([]any); return x }
func uid() string {
	b := make([]byte, 16)
	if _, e := rand.Read(b); e != nil {
		panic(e)
	}
	return hex.EncodeToString(b)
}
func clone[T any](v T) T {
	b, _ := json.Marshal(v)
	var out T
	_ = json.Unmarshal(b, &out)
	if src, ok := any(v).(*Session); ok && src != nil {
		dst := any(out).(*Session)
		dst.MCP = append([]string(nil), src.MCP...)
		dst.ToolBindingRevision = src.ToolBindingRevision
	}
	return out
}
func writeJSON(path string, v any) error {
	b, e := json.MarshalIndent(v, "", "  ")
	if e != nil {
		return e
	}
	if e = os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(path), ".tmp-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(b); e != nil {
		f.Close()
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	return os.Rename(f.Name(), path)
}

type Model struct {
	BaseURL string `json:"baseUrl"`
	Name    string `json:"name"`
	KeyEnv  string `json:"keyEnv"`
}
type Tool struct {
	ShellAllow  [][]string   `json:"shellAllow,omitempty"`
	Backend     string       `json:"backend,omitempty"`
	WASM        *WASMOptions `json:"wasm,omitempty"`
	Name        string       `json:"name"`
	Description string       `json:"description"`
	Command     string       `json:"command"`
	Args        []string     `json:"args"`
	Schema      Obj          `json:"inputSchema"`
	Enabled     bool         `json:"enabled"`
	Expose      bool         `json:"exposeMcp"`
	AllowModel  bool         `json:"allowModel"`
	Timeout     int          `json:"timeoutSeconds"`
}
type Agent struct {
	Name            string   `json:"name"`
	Command         string   `json:"command"`
	Args            []string `json:"args"`
	MCP             bool     `json:"connectLocalMcp"`
	ProtocolVersion int      `json:"protocolVersion,omitempty"`
}
type Config struct {
	PolicyRevision uint64        `json:"policyRevision,omitempty"`
	Identities     []Identity    `json:"identities,omitempty"`
	Workspaces     []Workspace   `json:"workspaces,omitempty"`
	Sandbox        SandboxPolicy `json:"sandbox"`
	Model          Model         `json:"model"`
	Tools          []Tool        `json:"tools"`
	Agents         []Agent       `json:"agents"`
	SkillDirs      []string      `json:"skillDirs"`
	MCPServers     []MCPConfig   `json:"mcpServers"`
	MCPToken       string        `json:"mcpToken,omitempty"`
}

func defaults(dir string) Config {
	return Config{Model: Model{"http://127.0.0.1:1234/v1", "local-model", "KEELTERM_MODEL_KEY"}, Tools: []Tool{}, Agents: []Agent{}, SkillDirs: []string{filepath.Join(dir, "skills")}, MCPServers: []MCPConfig{}, MCPToken: uid()}
}

type Event struct {
	Kind string `json:"kind"`
	Text string `json:"text,omitempty"`
	Data Obj    `json:"data,omitempty"`
	At   string `json:"at"`
}
type Session struct {
	prediction          *replyPrediction
	Schedules           map[string]*scheduledJob `json:"schedules,omitempty"`
	ToolBindingRevision uint64                   `json:"-"`
	HistoryRevision     uint64                   `json:"historyRevision,omitempty"`
	ReviewCursor        reviewCursor             `json:"reviewCursor,omitempty"`
	Profile             *SessionProfile          `json:"profile,omitempty"`
	ParentSessionID     string                   `json:"parentSessionId,omitempty"`
	ID                  string                   `json:"id"`
	Title               string                   `json:"title"`
	Cwd                 string                   `json:"cwd"`
	Agent               string                   `json:"agent"`
	MCP                 []string                 `json:"-"`
	RemoteID            string                   `json:"remoteId,omitempty"`
	Skills              []string                 `json:"skills"`
	Events              []Event                  `json:"events"`
	Messages            []Obj                    `json:"messages"`
	Updated             string                   `json:"updated"`
	Busy                bool                     `json:"busy"`
}
type App struct {
	visualPending  map[visualKey]*visualCaptureTicket // protected by mu
	nowVisualMCP   func() time.Time                   // internal idle-clock seam, protected by mu
	visualMCP      map[visualKey]*visualMCPLease      // session-owned, protected by mu
	visualEpoch    map[string]uint64                  // protected by mu
	visualOps      map[string]int                     // active producer-changing operations
	visualFrames   map[visualKey]*visualFrame         // protected by mu; volatile
	visualSlots    chan struct{}                      // bound simultaneous PNG decoding
	savePending    bool
	predictionsOff bool
	scheduleActive *scheduledRun
	collabActive   map[string]collabJob
	collabPending  []pendingCollab
	collabWorkflow *workflowJob
	collabStopping bool
	collabScopes   map[string]collabScope

	saf         embeddedWorkspaceFiles // installed before starting the embedded server
	audit       []SandboxAudit
	grants      map[string]PathGrant
	mu          sync.Mutex
	dir, store  string
	cfg         Config
	sessions    map[string]*Session
	running     map[string]context.CancelFunc
	peers       map[string]*Peer
	listeners   map[string]func(Event)
	acpOwners   map[string]string
	rewinding   map[string]bool
	token       string
	permissions map[string]*Permission
	changed     chan struct{}
	revision    uint64
	db          sessionStore
	terminals   map[string]*Terminal
	embedded    bool
	origin      string
}

func newApp(dir, store string) (*App, error) {
	a := &App{visualSlots: make(chan struct{}, 2), visualFrames: map[visualKey]*visualFrame{}, grants: map[string]PathGrant{}, dir: dir, store: filepath.Join(dir, store), acpOwners: map[string]string{}, rewinding: map[string]bool{}, sessions: map[string]*Session{}, running: map[string]context.CancelFunc{}, peers: map[string]*Peer{}, listeners: map[string]func(Event){}, token: uid(), permissions: map[string]*Permission{}, changed: make(chan struct{}), terminals: map[string]*Terminal{}}
	b, e := os.ReadFile(filepath.Join(dir, "config.json"))
	if errors.Is(e, os.ErrNotExist) {
		a.cfg = defaults(dir)
		if e = writeJSON(filepath.Join(dir, "config.json"), a.cfg); e != nil {
			return nil, e
		}
	} else if e != nil {
		return nil, e
	} else if e = json.Unmarshal(b, &a.cfg); e != nil {
		return nil, e
	}
	if e = a.loadPredictionPreference(); e != nil {
		return nil, e
	}
	if e = validateConfig(a.cfg); e != nil {
		return nil, e
	}
	a.db, e = openSessionStore(a.store)
	if e != nil {
		return nil, e
	}
	a.sessions, e = a.db.load()
	if e != nil {
		return nil, e
	}
	for _, s := range a.sessions {
		s.Busy = false
		for _, j := range s.Schedules {
			if j.Run != "" {
				j.Run = ""
				j.Last = "interrupted"
				j.Paused = true
			}
		}
		s.MCP = nil // Inbound ACP selections belong to an attached connection.
	}
	if e = a.loadGrants(); e != nil {
		return nil, e
	}
	if e = a.loadAudit(); e != nil {
		return nil, e
	}
	return a, nil
}
func (a *App) config() Config { a.mu.Lock(); defer a.mu.Unlock(); return clone(a.cfg) }

var errStaleConfig = errors.New("settings changed elsewhere; copy your edits, reload the page, then reapply them")

func (a *App) saveConfig(c Config) error {
	if e := validateConfig(c); e != nil {
		return e
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if c.PolicyRevision != a.cfg.PolicyRevision {
		return errStaleConfig
	}
	return a.saveConfigLocked(c)
}

// Caller holds a.mu; broadcast even when a write fails so the UI remains truthful.
func (a *App) signal() { a.revision++; close(a.changed); a.changed = make(chan struct{}) }
func (a *App) persist() error {
	a.signal()
	err := a.db.save(a.sessions)
	if err == nil {
		// Both stores commit the entire session set, including any pending turns.
		a.savePending = false
	}
	return err
}

// Turn output cannot be rolled back without losing work already performed.
func (a *App) persistTurnLocked() {
	if err := a.persist(); err != nil {
		a.savePending = true
		fmt.Fprintln(os.Stderr, "persist:", err)
	}
}

func (a *App) create(cwd, agent, title string, skills []string) (*Session, error) {
	return a.createProfile(cwd, agent, title, skills, "", "", "")
}
func (a *App) createProfile(cwd, agent, title string, skills []string, identity, workspace, instructions string) (*Session, error) {
	profile, root, harness, e := resolveSessionProfile(a.config(), identity, workspace, cwd, agent, instructions)
	if e != nil {
		return nil, e
	}
	cwd = root
	agent = harness
	profile.ExtraSkills = append([]string(nil), skills...)
	skills = mergedSkills(profile.Identity.Skills, skills)
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	cwd, e = filepath.Abs(cwd)
	if e != nil {
		return nil, e
	}
	i, e := os.Stat(cwd)
	if e != nil || !i.IsDir() {
		return nil, fmt.Errorf("invalid workspace: %s", cwd)
	}
	if agent == "" {
		agent = "local"
	}
	c := a.config()
	if agent != "local" {
		found := false
		for _, p := range c.Agents {
			if p.Name == agent {
				found = true
			}
		}
		if !found {
			return nil, errors.New("unknown agent")
		}
	}
	if title == "" {
		title = "New session"
	}
	s := &Session{Profile: profile, ID: uid(), Title: title, Cwd: cwd, Agent: agent, Skills: skills, Events: []Event{}, Messages: []Obj{}, Updated: time.Now().Format(time.RFC3339Nano)}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sessions[s.ID] = s
	if e = a.persist(); e != nil {
		delete(a.sessions, s.ID)
		return nil, e
	}
	return clone(s), nil
}
func (a *App) get(id string) (*Session, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.sessions[id]
	if s == nil {
		return nil, errors.New("unknown session")
	}
	return clone(s), nil
}
func (a *App) emit(id, kind, text string, data Obj) {
	a.mu.Lock()
	s := a.sessions[id]
	if s == nil {
		a.mu.Unlock()
		return
	}
	ev := Event{kind, text, data, time.Now().Format(time.RFC3339Nano)}
	s.Events = append(s.Events, ev)
	s.Updated = ev.At
	a.persistTurnLocked()
	cb := a.listeners[id]
	a.mu.Unlock()
	if cb != nil {
		cb(ev)
	}
}
func (a *App) addMessages(id string, m ...Obj) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if s := a.sessions[id]; s != nil {
		s.Messages = append(s.Messages, m...)
		a.persistTurnLocked()
	}
}
func (a *App) begin(id string) (context.Context, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s, err := a.idleSessionLocked(id)
	if err != nil {
		return nil, err
	}
	return a.startLocked(s), nil
}

func (a *App) idleSessionLocked(id string) (*Session, error) {
	if a.acpOwners[id] != "" {
		return nil, errors.New("session attached to ACP; close that connection first")
	}
	return a.checkIdleLocked(id)
}

func (a *App) checkIdleLocked(id string) (*Session, error) {
	s := a.sessions[id]
	if s == nil {
		return nil, errors.New("unknown session")
	}
	if s.Busy {
		return nil, errors.New("session busy")
	}
	return s, nil
}

func (a *App) startLocked(s *Session) context.Context {
	s.clearPrediction()
	a.preemptScheduleLocked()
	ctx, cancel := context.WithCancel(context.Background())
	a.running[s.ID] = cancel
	s.Busy = true
	a.signal()
	return ctx
}
func (a *App) end(id string) {
	defer a.kickCollab()
	a.mu.Lock()
	defer a.mu.Unlock()
	if f := a.running[id]; f != nil {
		f()
	}
	delete(a.running, id)
	if s := a.sessions[id]; s != nil {
		s.Busy = false
	}
	a.persistTurnLocked()
}
func (a *App) cancel(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if id != "" {
		a.clearVisualSessionLocked(id)
		a.clearVisualMCPSessionLocked(id)
	}
	if f := a.running[id]; f != nil {
		f()
	}
	for _, p := range a.permissions {
		if p.Session == id {
			select {
			case p.answer <- "":
			default:
			}
		}
	}
}
func (a *App) run(ctx context.Context, id, prompt string) error {
	s, e := a.get(id)
	if e != nil {
		return e
	}
	a.emit(id, "user", prompt, nil)
	return a.runTurn(ctx, s, prompt, false)
}

func (a *App) startPrompt(id, prompt string, predictReplies bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	s, err := a.idleSessionLocked(id)
	if err != nil {
		return err
	}
	// localTurn builds the request from the history before this prompt.
	prior := clone(s)
	before := *s
	ev := Event{Kind: "user", Text: prompt, At: time.Now().Format(time.RFC3339Nano)}
	s.Events = append(s.Events, ev)
	s.Updated = ev.At
	if s.Agent == "local" {
		s.Messages = append(s.Messages, Obj{"role": "user", "content": prompt})
	}
	if err := a.persist(); err != nil {
		*s = before
		return fmt.Errorf("保存失败，未发送：%w", err)
	}
	ctx := a.startLocked(s)
	ctx = context.WithValue(ctx, predictRepliesKey{}, predictReplies)
	go func() {
		defer a.end(id)
		_ = a.runTurn(context.WithValue(ctx, guiPromptKey{}, true), prior, prompt, true)
	}()
	return nil
}

func (a *App) runTurn(ctx context.Context, s *Session, prompt string, stored bool) error {
	var e error
	if s.Agent == "local" {
		e = a.localTurn(ctx, s, prompt, stored)
	} else {
		e = a.remote(ctx, s, prompt)
	}
	if e != nil {
		a.emit(s.ID, "error", e.Error(), nil)
	}
	return e
}
