package main

import (
	"errors"
	"strconv"
	"time"
)

func (v *ACP2) announceRewindCursor(sid string, ev Event) {
	if !v.rewind || ev.Kind != "user" || str(ev.Data["_rewindSession"]) != sid {
		return
	}
	id, mid := str(ev.Data["_rewindCursor"]), str(ev.Data["messageId"])
	if id == "" || mid == "" {
		return
	}
	v.update(sid, Obj{
		"sessionUpdate": "cursor_update", "cursorId": id,
		"capabilities": Obj{"rewind": Obj{}},
		"anchor":       Obj{"type": "user_message", "messageId": mid, "position": "before"},
	})
}

func (a *App) rewindPositionLocked(sid, owner, cursor string) (*Session, int, int, error) {
	bad := errors.New("invalid, stale or foreign rewind cursor")
	s := a.sessions[sid]
	if s == nil || a.acpOwners[sid] != owner || cursor == "" {
		return nil, 0, 0, bad
	}
	for i, ev := range s.Events {
		if ev.Kind != "user" || str(ev.Data["_rewindSession"]) != sid || str(ev.Data["_rewindCursor"]) != cursor {
			continue
		}
		at, err := strconv.Atoi(str(ev.Data["_rewindMessageIndex"]))
		if err != nil || at < 0 || at >= len(s.Messages) || str(s.Messages[at]["role"]) != "user" || str(s.Messages[at]["content"]) != ev.Text {
			return nil, 0, 0, bad
		}
		return s, i, at, nil
	}
	return nil, 0, 0, bad
}

func (v *ACP2) requestRewind(sid string, st *acp2Session, q RPC) {
	if !v.rewind || st == nil || st.closing || st.rewindReq != nil {
		v.w.reply(q.ID, nil, &RPCError{-32602, "rewind not negotiated or session not available"})
		return
	}
	cursor := str(q.Params["cursorId"])
	v.a.mu.Lock()
	_, _, _, err := v.a.rewindPositionLocked(sid, v.owner, cursor)
	if err == nil && v.a.collabWorkflow != nil && v.a.collabWorkflow.Source == sid {
		err = errors.New("stop active collaboration workflow before rewinding")
	}
	if err == nil {
		for _, job := range v.a.collabActive {
			if job.Source == sid {
				err = errors.New("stop active consultation before rewinding")
				break
			}
		}
	}
	if err == nil {
		v.a.rewinding[sid] = true
	}
	v.a.mu.Unlock()
	if err != nil {
		v.w.reply(q.ID, nil, &RPCError{-32602, err.Error()})
		return
	}
	v.drop(st)
	if st.active {
		st.rewindReq = &q
		v.a.cancel(sid)
		return
	}
	v.finishRewind(sid, st, q)
}

func (v *ACP2) finishRewind(sid string, st *acp2Session, q RPC) {
	st.rewindReq = nil
	defer func() { v.a.mu.Lock(); delete(v.a.rewinding, sid); v.a.mu.Unlock(); v.a.kickCollab() }()
	cursor := str(q.Params["cursorId"])
	removed, err := v.a.rewindSession(sid, v.owner, cursor)
	if err != nil {
		v.w.reply(q.ID, nil, &RPCError{-32602, err.Error()})
		return
	}
	for key, mid := range st.keys {
		if removed[mid] {
			// Keep a tombstone for retries from the old history during this connection.
			st.keys[key] = "!"
		}
	}
	v.update(sid, Obj{"sessionUpdate": "session_rewound", "cursorId": cursor})
	v.w.reply(q.ID, Obj{}, nil)
}

func (a *App) rewindSession(sid, owner, cursor string) (map[string]bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s, eventIndex, messageIndex, err := a.rewindPositionLocked(sid, owner, cursor)
	if err != nil {
		return nil, err
	}
	if s.Busy {
		return nil, errors.New("session still has active work")
	}
	old := *s
	removed := map[string]bool{}
	for _, ev := range s.Events[eventIndex:] {
		if ev.Kind == "user" {
			removed[str(ev.Data["messageId"])] = true
		}
	}
	s.Events = append([]Event{}, s.Events[:eventIndex]...)
	s.Messages = append([]Obj{}, s.Messages[:messageIndex]...)
	s.HistoryRevision++
	s.ReviewCursor = reviewCursor{}
	s.Updated = time.Now().Format(time.RFC3339Nano)
	if err := a.persist(); err != nil {
		*s = old
		return nil, err
	}
	a.clearVisualSessionLocked(sid)
	a.clearVisualMCPSessionLocked(sid)
	// Do not replay model-origin intents accepted under the discarded history.
	// Independent explicit GUI actions and external side effects are unchanged.
	a.dropPendingCollabLocked(func(p pendingCollab) bool { return p.Session == sid && p.Origin != "gui" })
	return removed, nil
}
