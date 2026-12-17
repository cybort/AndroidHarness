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

func bindToolContext(s *Session, c Config) toolContext {
	return toolContext{s.ID, s.HistoryRevision, c.PolicyRevision, s.ToolBindingRevision, s.Cwd, s.Profile, clone(s.MCP)}
}

func (a *App) checkToolContext(ctx context.Context, scope toolContext) (Config, error) {
	if err := ctx.Err(); err != nil {
		return Config{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.sessions[scope.SessionID]
	if s == nil || s.HistoryRevision != scope.HistoryRevision || s.ToolBindingRevision != scope.BindingRevision || s.Cwd != scope.Workspace || !reflect.DeepEqual(s.Profile, scope.Profile) || !reflect.DeepEqual(s.MCP, scope.MCP) || a.cfg.PolicyRevision != scope.RegistryRevision {
		return Config{}, policyError("POLICY_DENIED", "session tool context changed")
	}
	return clone(a.cfg), nil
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
	prior, previousRevision := s.MCP, s.ToolBindingRevision
	s.MCP = clone(names)
	s.ToolBindingRevision++
	if err := a.persist(); err != nil {
		s.MCP = prior
		s.ToolBindingRevision = previousRevision
		return err
	}
	a.acpOwners[id] = owner
	return nil
}
func (a *App) releaseACPSession(id, owner string) {
	defer a.kickCollab()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.acpOwners[id] == owner {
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
	return a.beginLocked(id)
}
