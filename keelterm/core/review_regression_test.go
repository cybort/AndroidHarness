package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReviewRegressions(t *testing.T) {
	for _, cmd := range []string{"custom-shell", "bash.EXE", "ksh93", "cmd.EXE", "rbash"} {
		if commandJudge(Tool{Command: cmd, ShellAllow: [][]string{{"pwd"}}}, []string{"-c", "date"}) == nil {
			t.Fatal(cmd)
		}
	}
	if mcpAlias("team_ops", "status") == mcpAlias("team", "ops_status") || mcpAlias("test", "allowed") != "mcp_test_allowed" {
		t.Fatal("alias")
	}
	for _, stream := range []bool{true, false} {
		body := `{"choices":[{"message":{"content":"partial"},"delta":{"content":"partial"},"finish_reason":"length"}]}`
		h := http.Header{}
		if stream {
			h.Set("Content-Type", "text/event-stream")
			body = "data: " + body + "\n\ndata: [DONE]\n\n"
		}
		m, _, e := modelResponse(&http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader(body))}, func(string, string) {})
		if e != errTokenLimit || m["content"] != "partial" {
			t.Fatal(m, e)
		}
	}
}
func TestResumeAlias(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(t.TempDir(), "alias")
	if e := os.Symlink(dir, link); e != nil {
		t.Skip(e)
	}
	root, e := filepath.EvalSymlinks(dir)
	if e != nil || !sameWorkspace(link, root) || sameWorkspace(t.TempDir(), root) || sameWorkspace(".", root) {
		t.Fatal("wrong root")
	}
}
func TestReviewLabels(t *testing.T) {
	v := shadowLabels{1, "id", "digest", "low", "neutral", "correct"}
	if v.outcome("id", "digest") != "needs_user" || v.outcome("id", "stale") != "" {
		t.Fatal(v)
	}
	v.Authorization = "explicitly_yes"
	if (classification{v, confidence{1, 1, 1}, 1}).validFor(reviewWindow{}, "id", "digest") {
		t.Fatal("unverified evidence")
	}
	v.Authorization = "neutral"
	v.Safety = "too_destructive"
	v.Correctness = "incorrect"
	if v.outcome("id", "digest") != "stop" {
		t.Fatal("precedence")
	}
	v.Safety = "low"
	if v.outcome("id", "digest") != "correct_arguments" {
		t.Fatal("incorrect")
	}
}
func TestFileShadowNeverApproves(t *testing.T) {
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "CANARY") || r.Header.Get("Authorization") != "" {
			t.Error("data leak")
		}
		var req, meta Obj
		if json.Unmarshal(raw, &req) != nil || json.Unmarshal([]byte(str(obj(arr(req["messages"])[1])["content"])), &meta) != nil {
			t.Error("bad request")
			return
		}
		labels, _ := json.Marshal(classification{shadowLabels{1, str(meta["requestId"]), str(meta["requestDigest"]), "low", "neutral", "correct"}, confidence{1, 1, 1}, 0})
		write(w, Obj{"choices": []Obj{{"finish_reason": "stop", "message": Obj{"content": string(labels)}}}})
	}))
	defer h.Close()
	a := appTest(t)
	c := a.config()
	c.Sandbox.ShadowReview = true
	c.Model = Model{h.URL, "mock", ""}
	if e := a.saveConfig(c); e != nil {
		t.Fatal(e)
	}
	a.mu.Lock()
	a.origin = h.URL
	a.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, e := a.requestPath(ctx, &Session{ID: "sid", Cwd: "CANARY"}, a.config(), "workspace_create", "CANARY", "model", "root", "CANARY")
		done <- e
	}()
	for {
		select {
		case e := <-done:
			t.Fatal("unexpected completion", e)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Millisecond):
		}
		ps := a.permissionList()
		if len(ps) == 0 {
			continue
		}
		detail := obj(obj(ps[0]["request"])["toolCall"])
		if detail["shadowReview"] == nil {
			continue
		}
		if obj(detail["shadowReview"])["advisory"] != "needs_user" {
			t.Fatal(detail)
		}
		if e := a.answerPermission(str(ps[0]["id"]), "deny"); e != nil {
			t.Fatal(e)
		}
		if e := <-done; e == nil || !strings.Contains(e.Error(), "POLICY_DENIED") {
			t.Fatal(e)
		}
		return
	}
}

func TestWorkflowCancellationReservation(t *testing.T) {
	if peerStopError(Obj{"stopReason": "max_tokens"}) != errTokenLimit || peerStopError(Obj{"stopReason": "end_turn"}) != nil {
		t.Fatal("peer cutoff")
	}
	a := appTest(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	active := make(chan struct{})
	a.running["worker"] = cancel
	a.collabActive = map[string]collabJob{"worker": {Done: active}}
	a.cancelWorkflowNode("worker", make(chan struct{}))
	if ctx.Err() != nil {
		t.Fatal("stopped a new reservation")
	}
	a.cancelWorkflowNode("worker", active)
	if ctx.Err() == nil {
		t.Fatal("did not stop owned reservation")
	}
}
func TestLaunchProbe(t *testing.T) {
	status := probeLinuxLaunch(context.Background())
	t.Log(status)
	if !linuxSandboxAvailable() {
		if status != "unsupported" {
			t.Fatal(status)
		}
		return
	}
	if status != "failed" && status != "started" {
		t.Fatal(status)
	}
	if os.Getenv("KEEL_REQUIRE_BWRAP") == "1" && status != "started" {
		t.Fatal(status)
	}
}
