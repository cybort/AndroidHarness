package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"time"
)

func (a *App) local(ctx context.Context, s *Session, prompt string) error {
	return a.localTurn(ctx, s, prompt, false)
}
func (a *App) localTurn(ctx context.Context, s *Session, prompt string, stored bool) error {
	c := a.config()
	model := c.Model
	if s.Profile != nil && s.Profile.Identity.Model != nil {
		model = *s.Profile.Identity.Model
	}
	if model.Name == "" || model.BaseURL == "" {
		return errors.New("configure a model first")
	}
	scope := bindToolContext(s, c)
	imported, clients := a.importMCP(ctx, s, c)
	defer func() {
		for _, cl := range clients {
			cl.close()
		}
	}()
	defs := []Obj{}
	for _, d := range append(toolDefs(c, "model"), a.extraToolDefs(c)...) {
		if !sessionToolAllowed(c, s, str(d["name"])) {
			continue
		}
		defs = append(defs, Obj{"type": "function", "function": Obj{"name": d["name"], "description": d["description"], "parameters": d["inputSchema"]}})
	}
	if a.collabToolAvailable(s.ID) {
		d := collabToolDef()
		defs = append(defs, Obj{"type": "function", "function": Obj{"name": d["name"], "description": d["description"], "parameters": d["inputSchema"]}})
	}
	collabAdvertised := false
	for _, d := range defs {
		if str(obj(d["function"])["name"]) == collabToolName {
			collabAdvertised = true
		}
	}
	for n, t := range imported {
		if !sessionToolAllowed(c, s, n) {
			continue
		}
		defs = append(defs, Obj{"type": "function", "function": t.def})
	}
	messages := append([]Obj{{"role": "system", "content": sessionInstructions(s, c)}}, s.Messages...)
	user := Obj{"role": "user", "content": prompt}
	messages = append(messages, user)
	if !stored {
		a.addMessages(s.ID, user)
	}
	for step := 0; step < 12; step++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		payload := Obj{"model": model.Name, "messages": messages, "tools": defs, "stream": true}
		b, _ := json.Marshal(payload)
		req, e := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(model.BaseURL, "/")+"/chat/completions", bytes.NewReader(b))
		if e != nil {
			return e
		}
		req.Header.Set("Content-Type", "application/json")
		if key := os.Getenv(model.KeyEnv); key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		client := &http.Client{Timeout: 10 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		res, e := client.Do(req)
		if e != nil {
			return e
		}
		msgID := uid()
		m, streamed, e := modelResponse(res, func(kind, text string) { a.emit(s.ID, kind, text, Obj{"messageId": msgID}) })
		if e != nil {
			if errors.Is(e, errTokenLimit) && str(m["content"]) != "" {
				if !streamed {
					a.emit(s.ID, "assistant", str(m["content"]), Obj{"messageId": msgID})
				}
				a.addMessages(s.ID, Obj{"role": "assistant", "content": m["content"]})
			}
			return e
		}
		clean := Obj{"role": "assistant", "content": m["content"]}
		calls := arr(m["tool_calls"])
		if len(calls) > 0 {
			clean["tool_calls"] = calls
		}
		// Provider continuation state is turn-local. Never add it to durable messages.
		wireMessage := clean
		if r, ok := m["reasoning_content"].(string); ok && len(calls) > 0 {
			wireMessage = Obj{"role": "assistant", "content": m["content"], "tool_calls": calls, "reasoning_content": r}
		}
		messages = append(messages, wireMessage)
		if txt := str(m["content"]); txt != "" && !streamed {
			a.emit(s.ID, "assistant", txt, Obj{"messageId": msgID})
		}
		if len(calls) == 0 {
			a.addMessages(s.ID, clean)
			if ctx.Value(predictRepliesKey{}) == true && ctx.Err() == nil && str(clean["content"]) != "" {
				a.startPrediction(s.ID, model, messages)
			}
			return nil
		}
		batch := []Obj{clean}
		reviewCtx := context.WithValue(ctx, reviewTurnKey{}, reviewTurn{len(s.Messages) + 1, clean})
		for _, v := range calls {
			call := obj(v)
			fn := obj(call["function"])
			name := str(fn["name"])
			id := str(call["id"])
			eventID := uid()
			args, e := parseArgs(str(fn["arguments"]))
			backend := toolBackend(c, name)
			if _, ok := imported[name]; ok {
				backend = "mcp"
			}
			a.emit(s.ID, "tool_start", name, Obj{"id": eventID, "arguments": args, "backend": backend})
			var out string
			if e == nil {
				live, scopeErr := a.checkToolContext(ctx, scope)
				if scopeErr != nil {
					e = scopeErr
				} else if !sessionToolAllowed(c, s, name) || !sessionToolAllowed(live, s, name) {
					e = policyError("POLICY_DENIED", "identity or workspace does not permit this tool")
				} else if name == collabToolName {
					if !collabAdvertised {
						e = errors.New("collaboration tool not advertised")
					} else if ctx.Err() != nil {
						e = ctx.Err()
					} else {
						out, e = a.collabTool(s.ID, "model", args)
					}
				} else if t, ok := imported[name]; ok {
					if !a.liveMCPAllowed(t.client.cfg, t.name, s) {
						e = policyError("POLICY_DENIED", "MCP authority changed")
					} else {
						out, e = t.call(ctx, args)
					}
				} else if isSandboxBuiltin(name) {
					if policyDigest(a.config()) != policyDigest(c) {
						e = policyError("POLICY_DENIED", "configuration changed")
					} else {
						out, e = a.invokeSandbox(reviewCtx, s, c, name, args, "model")
					}
				} else {
					var callCtx context.Context
					callCtx, e = a.prepareSnapshot(reviewCtx, s, c, name, "model")
					if e == nil {
						if ctx.Err() != nil {
							e = ctx.Err()
						} else if len(snapshotFromContext(callCtx)) > 0 && policyDigest(a.config()) != policyDigest(c) {
							e = policyError("POLICY_DENIED", "snapshot policy changed")
						} else {
							out, e = execTurnTool(callCtx, c, a.config(), name, args, s.Cwd)
						}
					}
				}
			}
			if _, guardErr := a.checkToolContext(ctx, scope); guardErr != nil {
				// Preserve earlier accepted replies only on cancellation while
				// this session and registry are still live. No unmatched calls.
				if ctx.Err() != nil && len(batch) > 1 {
					partial := clone(clean)
					partial["tool_calls"] = calls[:len(batch)-1]
					if err := a.savePartialToolBatch(scope, append([]Obj{partial}, batch[1:]...)); err != nil {
						guardErr = err
					}
				}
				// Publish only terminal status, never a revoked/cancelled result.
				a.emit(s.ID, "tool_end", "Tool ended without a usable result", Obj{"id": eventID, "name": name, "error": true, "backend": backend})
				return guardErr
			}
			if e != nil {
				out += "\nError: " + e.Error()
			}
			a.auditCall(s.ID, name, "model", backend, args, c, e)
			a.emit(s.ID, "tool_end", out, Obj{"id": eventID, "name": name, "error": e != nil, "backend": backend})
			tm := Obj{"role": "tool", "tool_call_id": id, "content": out}
			batch = append(batch, tm)
			messages = append(messages, tm)
		}
		a.addMessages(s.ID, batch...)
	}
	return errors.New("maximum 12 model steps reached")
}
