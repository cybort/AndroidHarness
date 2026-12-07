package main

import (
	"errors"
	"time"
)

type Permission struct {
	ID       string `json:"id"`
	Session  string `json:"session"`
	Request  Obj    `json:"request"`
	answer   chan string
	answered bool
}

func (a *App) permission(sid string, v Obj) Obj {
	p := &Permission{ID: uid(), Session: sid, Request: v, answer: make(chan string, 1)}
	a.mu.Lock()
	a.permissions[p.ID] = p
	a.mu.Unlock()
	a.emit(sid, "acp_update", "permission_requested", v)
	var option string
	select {
	case option = <-p.answer:
	case <-time.After(2 * time.Minute):
	}
	a.mu.Lock()
	delete(a.permissions, p.ID)
	a.signal()
	a.mu.Unlock()
	if option == "" {
		return Obj{"outcome": Obj{"outcome": "cancelled"}}
	}
	return Obj{"outcome": Obj{"outcome": "selected", "optionId": option}}
}
func (a *App) permissionList() []Obj {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []Obj{}
	for _, p := range a.permissions {
		out = append(out, Obj{"id": p.ID, "session": p.Session, "request": p.Request})
	}
	return out
}
func (a *App) answerPermission(id, option string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	p := a.permissions[id]
	if p == nil || p.answered {
		return errors.New("permission request expired")
	}
	valid := option == ""
	for _, o := range arr(p.Request["options"]) {
		if str(obj(o)["optionId"]) == option {
			valid = true
		}
	}
	if !valid {
		return errors.New("unknown permission option")
	}
	select {
	case p.answer <- option:
		p.answered = true
		return nil
	default:
		return errors.New("already answered")
	}
}
