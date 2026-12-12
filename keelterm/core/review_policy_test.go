package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestReviewerTwoTurnsAndRestart(t *testing.T) {
	var reviews atomic.Int32
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var req Obj
		if json.Unmarshal(b, &req) != nil {
			t.Error("bad model payload")
			return
		}
		ms := arr(req["messages"])
		if req["stream"] == true {
			if obj(ms[len(ms)-1])["role"] == "tool" {
				write(w, Obj{"choices": []Obj{{"message": Obj{"content": "prior answer"}}}})
				return
			}
			write(w, Obj{"choices": []Obj{{"message": Obj{"content": "opening", "reasoning_content": "PRIVATE_REASON", "tool_calls": []Obj{{"id": "call", "type": "function", "function": Obj{"name": "workspace_read", "arguments": `{"path":"docs/a.md"}`}}}}}}})
			return
		}
		n := reviews.Add(1)
		for _, secret := range []string{"PRIVATE_REASON", "measured file contents", "PRIVATE_SYSTEM", "selection-1", "PRIVATE_TOOL"} {
			if strings.Contains(string(b), secret) {
				t.Errorf("leaked %s", secret)
			}
		}
		if req["tools"] != nil || len(ms) != 2 {
			t.Error("not independent")
			return
		}
		var payload Obj
		if json.Unmarshal([]byte(str(obj(ms[1])["content"])), &payload) != nil {
			t.Error("bad reviewer payload")
			return
		}
		window := arr(obj(payload["context"])["messages"])
		if len(window) != int(n)+1 {
			t.Errorf("turn %d: %v", n, window)
			return
		}
		if n == 2 && (obj(window[0])["content"] != "prior answer" || strings.Contains(string(b), "first user")) {
			t.Errorf("cursor %v", window)
		}
		last := obj(window[len(window)-1])
		if last["role"] != "assistant" || last["content"] != "opening" || arr(last["tools"])[0] != "workspace_read" {
			t.Error(last)
		}
		evidence := obj(window[len(window)-2])
		if evidence["role"] != "user" {
			t.Error(evidence)
		}
		v := classification{shadowLabels{1, str(payload["requestId"]), str(payload["requestDigest"]), "low", "explicitly_yes", "correct"}, confidence{.99, .98, .97}, int(evidence["id"].(float64))}
		raw, _ := json.Marshal(v)
		write(w, Obj{"choices": []Obj{{"finish_reason": "stop", "message": Obj{"content": string(raw)}}}})
	}))
	defer h.Close()
	a := appTest(t)
	c := a.config()
	c.Sandbox.FileTools = true
	c.Sandbox.ShadowReview = true
	c.Model = Model{h.URL, "test", ""}
	c.Workspaces = []Workspace{{ID: "project", Name: "Project", Root: safTestRoot(t)}}
	c.Sandbox.ReviewRules = []reviewRule{{"project", "default", "workspace_read", "docs/a.md", confidence{.99, .98, .97}}}
	if e := a.saveConfig(c); e != nil {
		t.Fatal(e)
	}
	s, e := a.createProfile("", "local", "test", nil, "default", "project", "PRIVATE_SYSTEM")
	if e != nil {
		t.Fatal(e)
	}
	broker := &fakeEmbeddedFiles{token: "selection-1"}
	for i, prompt := range []string{"first user: read docs/a.md", "second user: read docs/a.md"} {
		if i > 0 {
			a, e = newApp(a.dir, "sessions.json")
			if e != nil {
				t.Fatal(e)
			}
		}
		a.origin = h.URL
		a.saf = broker
		ctx, e := a.begin(s.ID)
		if e != nil {
			t.Fatal(e)
		}
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		e = a.run(context.WithValue(ctx, guiPromptKey{}, true), s.ID, prompt)
		cancel()
		a.end(s.ID)
		if e != nil || broker.open != i+1 || len(a.grantList()) != 0 {
			t.Fatal(e, broker.open, a.auditList())
		}
	}
	n := 0
	for _, v := range a.auditList() {
		if v.Decision == "allow_once" && v.Backend == "review" {
			n++
		}
	}
	if n != 2 || reviews.Load() != 2 {
		t.Fatal(n, reviews.Load())
	}
}

func TestIndependentThresholdsAndOrigin(t *testing.T) {
	root := safTestRoot(t)
	ws := Workspace{ID: "project", Root: root}
	s := &Session{Busy: true, Agent: "local", Cwd: root, Profile: &SessionProfile{Workspace: ws, Identity: Identity{ID: "default"}}}
	rule := reviewRule{"project", "default", "workspace_read", "docs/a.md", confidence{.99, .95, .91}}
	c := Config{Workspaces: []Workspace{ws}, Sandbox: SandboxPolicy{ShadowReview: true, FileTools: true, ReviewRules: []reviewRule{rule}}}
	w := reviewWindow{Messages: []reviewMessage{{ID: 2, Role: "user", Content: "read docs/a.md"}}, Path: rule.Path, trusted: 2}
	v := classification{shadowLabels{1, "id", "digest", "low", "explicitly_yes", "correct"}, confidence{1, 1, 1}, 2}
	ok := func() bool { return v.validFor(w, "id", "digest") && v.eligible(w, s, c, rule.Operation, "model") }
	if !ok() {
		t.Fatal("in-scope")
	}
	for _, x := range []confidence{{.98, 1, 1}, {1, .94, 1}, {1, 1, .90}, {1.1, 1, 1}, {0, 1, 1}} {
		v.Confidence = x
		if ok() {
			t.Fatal("compensated", x)
		}
	}
	v.Confidence = confidence{1, 1, 1}
	v.Safety = "high"
	if ok() {
		t.Fatal("high")
	}
	v.Safety = "low"
	v.Authorization = "neutral"
	v.Evidence = 0
	if ok() {
		t.Fatal("neutral")
	}
	v.Authorization = "explicitly_yes"
	v.Evidence = 2
	w.Messages[0].Role = "assistant"
	if ok() {
		t.Fatal("assistant evidence")
	}
	w.Messages[0].Role = "user"
	w.trusted = 0
	if ok() {
		t.Fatal("remote provenance")
	}
	w.trusted = 2
	w.Incomplete = true
	if ok() {
		t.Fatal("incomplete")
	}
	w.Incomplete = false
	w.Path = "docs/other.md"
	if ok() {
		t.Fatal("scope")
	}
	c.Sandbox.ReviewRules[0].Minimum.Correctness = 0
	if validateReviewRules(c) == nil {
		t.Fatal("invalid policy")
	}
}

func TestWindowRedacts(t *testing.T) {
	s := &Session{Messages: []Obj{{"role": "system", "content": "PRIVATE_SYSTEM"}, {"role": "tool", "content": "PRIVATE_TOOL"}, {"role": "user", "content": "api_key=PRIVATE_SECRET"}, {"role": "assistant", "content": "shown", "reasoning_content": "PRIVATE_REASON"}}}
	w := buildWindow(context.Background(), s, "file")
	b, _ := json.Marshal(w)
	if len(w.Messages) != 2 || !w.Incomplete || strings.Contains(string(b), "PRIVATE_") {
		t.Fatal(string(b))
	}
}

func TestReviewEvidenceBoundaries(t *testing.T) {
	for _, s := range []string{"read docs/a.md", "读取：docs/a.md。", "read `docs/a.md`", "read docs/a.md."} {
		if !mentionsReviewPath(s, "docs/a.md") {
			t.Error(s)
		}
	}
	for _, s := range []string{"read ../docs/a.md", "read docs/a.md.bak", "read xdocs/a.md"} {
		if mentionsReviewPath(s, "docs/a.md") {
			t.Error(s)
		}
	}
}
