package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// v2 preview adapter. One connection owns attached sessions; held prompts are FIFO.
type ACP2 struct {
	a        *App
	w        *Wire
	mu       sync.Mutex
	attached map[string]*acp2Session
	wg       sync.WaitGroup
	closed   bool
	owner    string
	rewind   bool
}
type acp2Session struct {
	active    bool
	closing   bool
	queue     []RPC
	keys      map[string]string
	closeReq  *RPC
	rewindReq *RPC
}

func newACP2(a *App, w *Wire) *ACP2 {
	return &ACP2{a: a, w: w, attached: map[string]*acp2Session{}, owner: uid()}
}
func (v *ACP2) initialize(q RPC) {
	_, v.rewind = obj(obj(q.Params["capabilities"])["session"])["rewind"].(map[string]any)
	v.w.reply(q.ID, Obj{"protocolVersion": 2, "info": Obj{"name": "keelterm", "version": "0.5.3-preview"}, "capabilities": Obj{"session": Obj{"mcp": Obj{"stdio": Obj{}, "http": Obj{}}}}, "authMethods": []Obj{}}, nil)
}
func (v *ACP2) update(id string, u Obj) {
	v.w.notify("session/update", Obj{"sessionId": id, "update": u})
}
func (v *ACP2) state(id, state, reason string, e error) {
	u := Obj{"sessionUpdate": "state_update", "state": state}
	if reason != "" {
		u["stopReason"] = reason
	}
	if e != nil {
		u["error"] = Obj{"code": -32000, "message": e.Error()}
	}
	v.update(id, u)
}
func v2Event(ev Event, fallback string) Obj {
	msg := str(ev.Data["messageId"])
	if msg == "" {
		msg = fallback
	}
	block := Obj{"type": "text", "text": ev.Text}
	switch ev.Kind {
	case "user":
		return Obj{"sessionUpdate": "user_message", "messageId": msg, "content": []Obj{block}}
	case "assistant":
		return Obj{"sessionUpdate": "agent_message", "messageId": msg, "content": []Obj{block}}
	case "assistant_chunk", "reasoning_chunk":
		k := "agent_message_chunk"
		if ev.Kind == "reasoning_chunk" {
			k = "agent_thought_chunk"
		}
		return Obj{"sessionUpdate": k, "messageId": msg, "content": block}
	case "tool_start":
		return Obj{"sessionUpdate": "tool_call_update", "toolCallId": ev.Data["id"], "title": ev.Text, "kind": "execute", "status": "in_progress", "rawInput": ev.Data["arguments"]}
	case "tool_end":
		status := "completed"
		if ev.Data["error"] == true {
			status = "failed"
		}
		return Obj{"sessionUpdate": "tool_call_update", "toolCallId": ev.Data["id"], "status": status, "rawOutput": ev.Text}
	}
	return nil
}
func (v *ACP2) handle(q RPC) {
	v.mu.Lock()
	defer v.mu.Unlock()
	p := q.Params
	sid := str(p["sessionId"])
	bad := func(msg string) { v.w.reply(q.ID, nil, &RPCError{-32602, msg}) }
	missing := func() { v.w.reply(q.ID, nil, &RPCError{-32002, "unknown or unattached session"}) }
	st := v.attached[sid]
	switch q.Method {
	case "initialize":
		bad("already initialized")
	case "session/new", "session/resume":
		cwd := str(p["cwd"])
		if !filepath.IsAbs(cwd) {
			bad("absolute cwd required")
			return
		}
		if len(arr(p["additionalDirectories"])) > 0 {
			bad("additional directories not supported")
			return
		}
		names, e := v.a.approveInbound(p["mcpServers"])
		if e != nil {
			bad(e.Error())
			return
		}
		if q.Method == "session/new" {
			s, e := v.a.create(cwd, "local", "ACP session", nil)
			if e != nil {
				bad(e.Error())
				return
			}
			sid = s.ID
			if e := v.a.claimACPSession(sid, v.owner, names); e != nil {
				bad(e.Error())
				return
			}
			v.attached[sid] = &acp2Session{keys: map[string]string{}}
			v.w.reply(q.ID, Obj{"sessionId": sid}, nil)
			return
		}
		s, e := v.a.get(sid)
		if e != nil {
			missing()
			return
		}
		if s.Busy || st != nil && (st.active || st.rewindReq != nil) {
			bad("cannot resume while active in preview adapter")
			return
		}
		if !sameWorkspace(cwd, s.Cwd) {
			bad("workspace mismatch")
			return
		}
		if p["replayFrom"] != nil && str(obj(p["replayFrom"])["type"]) != "start" {
			bad("unsupported replay cursor")
			return
		}
		if e := v.a.claimACPSession(sid, v.owner, names); e != nil {
			bad(e.Error())
			return
		}
		if st == nil {
			st = &acp2Session{keys: map[string]string{}}
			v.attached[sid] = st
		}
		if p["replayFrom"] != nil {
			seen := map[string]bool{}
			for i, ev := range s.Events {
				u := v2Event(ev, fmt.Sprintf("legacy-%s-%d", sid, i))
				if u != nil {
					if str(u["sessionUpdate"]) == "agent_message_chunk" || str(u["sessionUpdate"]) == "agent_thought_chunk" {
						key := str(u["sessionUpdate"]) + str(u["messageId"])
						if !seen[key] {
							seen[key] = true
							k := strings.TrimSuffix(str(u["sessionUpdate"]), "_chunk")
							v.update(sid, Obj{"sessionUpdate": k, "messageId": u["messageId"], "content": []Obj{}})
						}
					}
					v.update(sid, u)
					v.announceRewindCursor(sid, ev)
				}
			}
			v.update(sid, Obj{"sessionUpdate": "replay_complete"})
		}
		v.state(sid, "idle", "", nil)
		v.w.reply(q.ID, Obj{}, nil)
	case "session/list":
		cwd := str(p["cwd"])
		// Older sessions may still store the original symlink path.
		resolved := cwd
		if filepath.IsAbs(cwd) {
			if root, err := filepath.EvalSymlinks(filepath.Clean(cwd)); err == nil {
				resolved = root
			}
		}
		v.a.mu.Lock()
		list := []Obj{}
		for _, s := range v.a.sessions {
			if cwd == "" || s.Cwd == cwd || s.Cwd == resolved {
				list = append(list, Obj{"sessionId": s.ID, "cwd": s.Cwd, "title": s.Title, "updatedAt": s.Updated})
			}
		}
		v.a.mu.Unlock()
		sort.Slice(list, func(i, j int) bool { return str(list[i]["sessionId"]) < str(list[j]["sessionId"]) })
		if str(p["cursor"]) != "" {
			bad("unsupported cursor")
			return
		}
		v.w.reply(q.ID, Obj{"sessions": list}, nil)
	case "session/rewind":
		v.requestRewind(sid, st, q)
	case "session/prompt":
		if st == nil || st.closing || st.rewindReq != nil {
			missing()
			return
		}
		text, e := promptText(p)
		if e != nil {
			bad(e.Error())
			return
		}
		_ = text
		key := str(p["idempotencyKey"])
		if key != "" && st.keys[key] == "!" {
			bad("prompt key was removed by rewind")
			return
		}
		if key != "" && st.keys[key] != "" {
			v.w.reply(q.ID, Obj{"messageId": st.keys[key]}, nil)
			return
		}
		if st.active {
			if len(st.queue) >= 128 {
				v.w.reply(q.ID, nil, &RPCError{-32000, "prompt queue capacity exceeded"})
				return
			}
			st.queue = append(st.queue, q)
			return
		}
		v.startLocked(sid, st, q)
	case "session/cancel":
		if st == nil {
			missing()
			return
		}
		v.drop(st)
		v.a.cancel(sid)
		v.w.reply(q.ID, Obj{}, nil)
	case "session/close":
		if st == nil || st.rewindReq != nil {
			missing()
			return
		}
		v.drop(st)
		if st.active {
			st.closing = true
			st.closeReq = &q
			v.a.cancel(sid)
		} else {
			delete(v.attached, sid)
			v.a.releaseACPSession(sid, v.owner)
			v.w.reply(q.ID, Obj{}, nil)
		}
	case "$/cancel_request":
		target := fmt.Sprint(p["requestId"])
		for _, st := range v.attached {
			for i, x := range st.queue {
				if string(x.ID) == target || strings.Trim(string(x.ID), "\"") == target {
					st.queue = append(st.queue[:i], st.queue[i+1:]...)
					v.w.reply(x.ID, nil, &RPCError{-32800, "request cancelled"})
					return
				}
			}
		}
	default:
		v.w.reply(q.ID, nil, &RPCError{-32601, "method not found"})
	}
}
func promptText(p Obj) (string, error) {
	blocks := arr(p["prompt"])
	if len(blocks) == 0 {
		return "", errors.New("empty prompt")
	}
	xs := []string{}
	for _, x := range blocks {
		b := obj(x)
		if str(b["type"]) != "text" {
			return "", errors.New("only text prompts supported")
		}
		t, ok := b["text"].(string)
		if !ok {
			return "", errors.New("invalid text")
		}
		xs = append(xs, t)
	}
	return strings.Join(xs, "\n"), nil
}
func (v *ACP2) drop(st *acp2Session) {
	for _, q := range st.queue {
		v.w.reply(q.ID, nil, &RPCError{-32800, "prompt cancelled before insertion"})
	}
	st.queue = nil
}
func (v *ACP2) startLocked(id string, st *acp2Session, q RPC) {
	text, e := promptText(q.Params)
	if e != nil {
		v.w.reply(q.ID, nil, e)
		return
	}
	key := str(q.Params["idempotencyKey"])
	if key != "" && st.keys[key] != "" {
		v.w.reply(q.ID, Obj{"messageId": st.keys[key]}, nil)
		return
	}
	ctx, e := v.a.beginACPSession(id, v.owner)
	if e != nil {
		v.w.reply(q.ID, nil, e)
		return
	}
	s, e := v.a.get(id)
	if e != nil {
		v.a.end(id)
		v.w.reply(q.ID, nil, e)
		return
	}
	mid := uid()
	ev := Event{"user", text, Obj{"messageId": mid, "_rewindCursor": uid(), "_rewindSession": id}, time.Now().Format(time.RFC3339Nano)}
	v.a.mu.Lock()
	ss := v.a.sessions[id]
	ev.Data["_rewindMessageIndex"] = strconv.Itoa(len(ss.Messages))
	ss.Events = append(ss.Events, ev)
	ss.Messages = append(ss.Messages, Obj{"role": "user", "content": text})
	ss.Updated = ev.At
	e = v.a.persist()
	if e != nil {
		ss.Events = ss.Events[:len(ss.Events)-1]
		ss.Messages = ss.Messages[:len(ss.Messages)-1]
	}
	if e == nil {
		v.a.listeners[id] = func(e Event) {
			if u := v2Event(e, uid()); u != nil {
				v.update(id, u)
			}
		}
	}
	v.a.mu.Unlock()
	if e != nil {
		v.a.end(id)
		v.w.reply(q.ID, nil, e)
		return
	}
	if key != "" {
		st.keys[key] = mid
	}
	st.active = true
	v.update(id, v2Event(ev, mid))
	v.announceRewindCursor(id, ev)
	v.w.reply(q.ID, Obj{"messageId": mid}, nil)
	v.state(id, "running", "", nil)
	v.wg.Add(1)
	go func() {
		defer v.wg.Done()
		e := v.a.localTurn(ctx, s, text, true)
		reason := "end_turn"
		if ctx.Err() != nil {
			reason = "cancelled"
			e = nil
		} else if e != nil {
			if errors.Is(e, errTokenLimit) {
				reason = "max_tokens"
				e = nil
			} else {
				reason = "error"
				v.a.emit(id, "error", e.Error(), nil)
			}
		}
		v.a.mu.Lock()
		delete(v.a.listeners, id)
		v.a.mu.Unlock()
		v.mu.Lock()
		if st.rewindReq != nil {
			v.a.mu.Lock()
			v.a.dropPendingCollabLocked(func(p pendingCollab) bool { return p.Session == id && p.Origin != "gui" })
			v.a.mu.Unlock()
		}
		v.a.end(id)
		defer v.mu.Unlock()
		v.state(id, "idle", reason, e)
		st.active = false
		if st.rewindReq != nil {
			v.finishRewind(id, st, *st.rewindReq)
		}
		if st.closing {
			delete(v.attached, id)
			v.a.releaseACPSession(id, v.owner)
			if st.closeReq != nil {
				v.w.reply(st.closeReq.ID, Obj{}, nil)
			}
			return
		}
		for !v.closed && !st.active && len(st.queue) > 0 {
			q := st.queue[0]
			st.queue = st.queue[1:]
			v.startLocked(id, st, q)
		}
	}()
}
func (v *ACP2) shutdown() {
	v.mu.Lock()
	v.closed = true
	for id, st := range v.attached {
		v.drop(st)
		v.a.cancel(id)
	}
	v.mu.Unlock()
	v.wg.Wait()
	v.mu.Lock()
	defer v.mu.Unlock()
	for id := range v.attached {
		v.a.releaseACPSession(id, v.owner)
	}
}

// Used by the client: v2 acknowledges insertion separately from completion.
func (p *Peer) promptV2(ctx context.Context, text string, capture *acpResultCapture) error {
	for {
		select {
		case <-p.states:
			continue
		default:
			goto drained
		}
	}
drained:
	callctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ack := make(chan error, 1)
	go func() {
		r, e := p.callCapturing(callctx, "session/prompt", Obj{"sessionId": p.remoteID, "prompt": []Obj{{"type": "text", "text": text}}, "idempotencyKey": uid()}, capture)
		if e == nil && str(r["messageId"]) == "" {
			e = errors.New("missing v2 messageId")
		}
		ack <- e
	}()
	var final Obj
	acked, foreground := false, false
	for {
		if acked && final != nil {
			return peerStopError(final)
		}
		select {
		case e := <-ack:
			if e != nil {
				return e
			}
			acked = true
		case event := <-p.states:
			if str(event["sessionId"]) != p.remoteID {
				continue
			}
			u := obj(event["update"])
			switch str(u["state"]) {
			case "running", "requires_action":
				foreground = true
			case "idle":
				// A repeated or startup idle snapshot is not a turn boundary.
				if capture == nil || foreground {
					final = u
				}
			}
		case <-p.done:
			return errors.New("ACP process exited")
		case <-ctx.Done():
			p.wire.notify("session/cancel", Obj{"sessionId": p.remoteID})
			timer := time.NewTimer(5 * time.Second)
			defer timer.Stop()
			for {
				select {
				case event := <-p.states:
					if str(event["sessionId"]) != p.remoteID {
						continue
					}
					u := obj(event["update"])
					if str(u["state"]) == "idle" {
						return ctx.Err()
					}
				case <-p.done:
					return ctx.Err()
				case <-timer.C:
					p.close()
					return ctx.Err()
				}
			}
		}
	}
}

func peerStopError(final Obj) error {
	switch str(final["stopReason"]) {
	case "max_tokens":
		return errTokenLimit
	case "cancelled":
		return context.Canceled
	case "error":
		return fmt.Errorf("ACP turn error: %v", final["error"])
	case "refusal", "max_turn_requests":
		return fmt.Errorf("ACP turn stopped: %s", str(final["stopReason"]))
	}
	return nil
}
