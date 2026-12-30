package main

import (
	"context"
	"reflect"
)

// toolContext binds a request to the registry, workspace and session history
// that admitted it. Wire tool-call IDs are only provider-local identifiers.
type toolContext struct {
	SessionID        string
	HistoryRevision  uint64
	RegistryRevision uint64
	BindingRevision  uint64
	Workspace        string
	Profile          *SessionProfile
	MCP              []string
}

// JSON snapshots omit empty optional skill lists. Their nil/empty distinction
// carries no authority, unlike AllowedTools (nil permits, [] denies all).
func canonicalToolProfile(p *SessionProfile) *SessionProfile {
	if p == nil {
		return nil
	}
	c := *p
	if len(c.ExtraSkills) == 0 {
		c.ExtraSkills = nil
	}
	if len(c.Identity.Skills) == 0 {
		c.Identity.Skills = nil
	}
	return &c
}

func bindToolContext(s *Session, c Config) toolContext {
	return toolContext{s.ID, s.HistoryRevision, c.PolicyRevision, s.ToolBindingRevision, s.Cwd, canonicalToolProfile(s.Profile), clone(s.MCP)}
}

func (a *App) checkToolContext(ctx context.Context, scope toolContext) (Config, error) {
	if err := ctx.Err(); err != nil {
		return Config{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.validateToolContextLocked(scope); err != nil {
		return Config{}, err
	}
	return clone(a.cfg), nil
}
func (a *App) validateToolContextLocked(scope toolContext) error {
	s := a.sessions[scope.SessionID]
	if s == nil || s.HistoryRevision != scope.HistoryRevision || s.ToolBindingRevision != scope.BindingRevision || s.Cwd != scope.Workspace || !reflect.DeepEqual(canonicalToolProfile(s.Profile), scope.Profile) || !reflect.DeepEqual(s.MCP, scope.MCP) || a.cfg.PolicyRevision != scope.RegistryRevision {
		return policyError("POLICY_DENIED", "session tool context changed")
	}
	return a.checkStoredSessionLocked(scope.SessionID)
}
func (a *App) savePartialToolBatch(scope toolContext, batch []Obj) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.validateToolContextLocked(scope); err != nil {
		return err
	}
	s := a.sessions[scope.SessionID]
	prior := s.Messages
	s.Messages = append(s.Messages, batch...)
	if err := a.persist(); err != nil {
		s.Messages = prior
		return err
	}
	return nil
}

func (a *App) claimACPSession(id, owner string, names []string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.sessions[id]
	if s == nil || s.Agent != "local" {
		return policyError("POLICY_DENIED", "unknown or non-local session")
	}
	if s.Busy || a.acpOwners[id] != "" && a.acpOwners[id] != owner {
		return policyError("POLICY_DENIED", "session busy or attached to another ACP connection")
	}
	if e := a.checkStoredSessionLocked(id); e != nil {
		return e
	}
	if r := a.scheduleActive; r != nil && r.sid == id {
		r.cancel()
	}
	a.clearVisualSessionLocked(id)
	a.clearVisualMCPSessionLocked(id)
	s.MCP = append([]string(nil), names...)
	s.ToolBindingRevision++
	a.signal()
	a.acpOwners[id] = owner
	return nil
}
func (a *App) releaseACPSession(id, owner string) {
	defer a.kickCollab()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.acpOwners[id] == owner {
		a.clearVisualSessionLocked(id)
		a.clearVisualMCPSessionLocked(id)
		if s := a.sessions[id]; s != nil {
			s.MCP = nil
			s.ToolBindingRevision++
		}
		delete(a.acpOwners, id)
		a.signal()
	}
}
func (a *App) beginACPSession(id, owner string) (context.Context, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.acpOwners[id] != owner {
		return nil, policyError("POLICY_DENIED", "unattached ACP session")
	}
	if e := a.checkStoredSessionLocked(id); e != nil {
		return nil, e
	}
	s, err := a.checkIdleLocked(id)
	if err != nil {
		return nil, err
	}
	return a.startLocked(s), nil
}

func (a *App) checkStoredSessionLocked(id string) error {
	if db, ok := a.db.(interface{ verifySession(string) error }); ok {
		return db.verifySession(id)
	}
	return nil
}
