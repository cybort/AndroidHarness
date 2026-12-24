package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPredictionFilters(t *testing.T) {
	history := []Obj{
		{"role": "user", "content": "如何切换身份？"},
		{"role": "assistant", "content": "这里是切换步骤和配置示例。"},
	}
	raw := `[
		{"text":"如何切换身份","intent":"身份","gap":"a"},
		{"text":"请给出配置示例","intent":"配置","gap":"b"},
		{"text":"补充并发测试","intent":"并发验证","gap":"c"},
		{"text":"覆盖多用户竞争场景","intent":"并发验证","gap":"d"},
		{"text":"请补充并发测试！","intent":"测试","gap":"e"},
		{"text":"解释失败原因","intent":"诊断","gap":"f"},
		{"text":"执行工具","intent":"执行","gap":""}
	]`
	if got := filterReplies(raw, history); !reflect.DeepEqual(got, []string{"补充并发测试", "解释失败原因"}) {
		t.Fatal(got)
	}
	if len(filterReplies("invalid", nil)) != 0 || !similarReply("addaregressiontest", "addregressiontests") {
		t.Fatal("invalid response or near duplicate handling")
	}
	var options []Obj
	for _, n := range []string{"一", "二", "三", "四", "五", "六", "七"} {
		options = append(options, Obj{"text": "选" + n, "intent": n, "gap": "选择"})
	}
	b, _ := json.Marshal(options)
	if len(filterReplies(string(b), nil)) != 6 {
		t.Fatal("limit")
	}
}

func TestPredictionRequest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body Obj
		if json.NewDecoder(r.Body).Decode(&body) != nil || body["tools"] != nil || body["model"] != "chosen" {
			t.Error("unexpected payload")
		}
		wire, _ := json.Marshal(body["messages"])
		if strings.Contains(string(wire), "PRIVATE") || !strings.Contains(string(wire), "latest") {
			t.Error("wrong prediction context")
		}
		m := Obj{"content": `[{"text":"Add tests","intent":"coverage","gap":"untested"}]`}
		json.NewEncoder(w).Encode(Obj{"choices": []Obj{{"message": m}}})
	}))
	defer srv.Close()
	got := predictReplies(context.Background(), Model{BaseURL: srv.URL, Name: "chosen"}, []Obj{
		{"role": "system", "content": "PRIVATE"},
		{"role": "tool", "content": "PRIVATE"},
		{"role": "user", "content": "fix bug"},
		{"role": "assistant", "content": "latest", "reasoning_content": "PRIVATE"},
	})
	if len(got) != 1 || got[0] != "Add tests" {
		t.Fatal(got)
	}
}

func TestPredictionLifetime(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &Session{ID: "one", Events: []Event{{At: "a"}}}
	s.prediction = &replyPrediction{cancel: cancel, count: 1, last: "a", replies: []string{"next"}}
	a := &App{sessions: map[string]*Session{s.ID: s}}
	snapshot := clone(s)
	if snapshot.prediction != nil || len(a.repliesFor(snapshot)) != 1 {
		t.Fatal("must be transient and visible to matching snapshot")
	}
	s.Events[0].At = "b"
	if len(a.repliesFor(snapshot)) != 0 {
		t.Fatal("stale replies")
	}
	s.clearPrediction()
	if ctx.Err() == nil || s.prediction != nil {
		t.Fatal("prediction not canceled")
	}
}

func TestPredictionOpenChoices(t *testing.T) {
	for _, tc := range []struct {
		answer  string
		choices []string
	}{
		{"Use SQLite or use JSON?", []string{"Use SQLite", "Use JSON"}},
		{"配置示例已经提供。你希望怎么处理？\n- 修复并补测，不合并\n- 先保留现状", []string{"修复并补测，不合并", "先保留现状"}},
		{"配置示例已经提供。修复并补测还是先保留现状？", []string{"修复并补测", "先保留现状"}},
	} {
		history := []Obj{{"role": "user", "content": "如何配置？"}, {"role": "assistant", "content": "这里是配置示例。"}, {"role": "user", "content": "继续"}, {"role": "assistant", "content": tc.answer}}
		raw, _ := json.Marshal([]Obj{{"text": tc.choices[0], "intent": "first", "gap": "open choice"}, {"text": tc.choices[1], "intent": "second", "gap": "open choice"}, {"text": "请给出配置示例", "intent": "example", "gap": "already done"}, {"text": "如何配置", "intent": "config", "gap": "already answered"}})
		if got := filterReplies(string(raw), history); !reflect.DeepEqual(got, tc.choices) {
			t.Fatalf("%q: got %v want %v", tc.answer, got, tc.choices)
		}
	}
	// A delivered statement before an inline question must remain in history.
	raw := `[{"text":"配置示例","intent":"example","gap":"already delivered"},{"text":"Use SQLite","intent":"db","gap":"open"}]`
	if got := filterReplies(raw, []Obj{{"role": "assistant", "content": "已提供配置示例。Use SQLite or use JSON?"}}); !reflect.DeepEqual(got, []string{"Use SQLite"}) {
		t.Fatal(got)
	}
}

func TestPredictionCompletedBulletIsNotChoice(t *testing.T) {
	raw := `[{"text":"配置信息","intent":"config","gap":"already delivered"}]`
	if got := filterReplies(raw, []Obj{{"role": "assistant", "content": "What changed?\n- 配置信息"}}); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestPredictionTokenLimit(t *testing.T) {
	for _, tc := range []struct {
		name, field string
		limit       float64
	}{{"local-model", "max_tokens", 768}, {"o3-mini", "max_completion_tokens", 2048}, {"gpt-5", "max_completion_tokens", 2048}} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				var body Obj
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				other := "max_tokens"
				if tc.field == other {
					other = "max_completion_tokens"
				}
				if body[tc.field] != tc.limit || body[other] != nil {
					t.Errorf("wrong cap: %v", body)
					w.WriteHeader(400)
					return
				}
				json.NewEncoder(w).Encode(Obj{"choices": []Obj{{"message": Obj{"content": `[{"text":"Add tests","intent":"coverage","gap":"untested"}]`}}}})
			}))
			defer server.Close()
			got := predictReplies(t.Context(), Model{Name: tc.name, BaseURL: server.URL}, nil)
			if !reflect.DeepEqual(got, []string{"Add tests"}) || requests.Load() != 1 {
				t.Fatalf("got %v, calls %d", got, requests.Load())
			}
		})
	}
	if !usesCompletionTokenLimit(Model{BaseURL: "https://api.openai.com/v1", Name: "alias"}) || usesCompletionTokenLimit(Model{BaseURL: "https://api.openai.com.example.net/v1", Name: "alias"}) {
		t.Fatal("incorrect host match")
	}
}

func TestPredictionPreferenceAcrossGUIReopen(t *testing.T) {
	a := appTest(t)
	var calls atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		json.NewEncoder(w).Encode(Obj{"choices": []Obj{{"message": Obj{"content": "done"}}}})
	}))
	defer model.Close()
	cfg := a.config()
	cfg.Model = Model{Name: "local-model", BaseURL: model.URL}
	if err := a.saveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	s, err := a.create(a.dir, "local", "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	start := func(app *App) (string, func()) {
		t.Helper()
		ctx, cancel := context.WithCancel(t.Context())
		ready := make(chan string, 1)
		done := make(chan error, 1)
		go func() { done <- app.serveGUIContext(ctx, 0, true, func(v string) { ready <- v }) }()
		select {
		case u := <-ready:
			return u, func() {
				cancel()
				if e := <-done; e != nil {
					t.Error(e)
				}
			}
		case e := <-done:
			cancel()
			t.Fatal(e)
		case <-time.After(5 * time.Second):
			cancel()
			t.Fatal("GUI timeout")
		}
		return "", func() {}
	}
	api := func(app *App, base, path string, body Obj, authenticated bool, want int) Obj {
		t.Helper()
		method := "GET"
		var b []byte
		if body != nil {
			method = "POST"
			b, _ = json.Marshal(body)
		}
		req, e := http.NewRequestWithContext(t.Context(), method, base+"/api/"+path, bytes.NewReader(b))
		if e != nil {
			t.Fatal(e)
		}
		if authenticated {
			req.Header.Set("Authorization", "Bearer "+app.token)
		}
		res, e := (&http.Client{Timeout: 5 * time.Second}).Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("%s got %d want %d", path, res.StatusCode, want)
		}
		var result Obj
		if want == 200 {
			if e = json.NewDecoder(res.Body).Decode(&result); e != nil {
				t.Fatal(e)
			}
		}
		return result
	}
	u, stop := start(a)
	defer func() {
		if stop != nil {
			stop()
		}
	}()
	if api(a, u, "state", nil, true, 200)["predictionsEnabled"] != true {
		t.Fatal("default disabled")
	}
	api(a, u, "predictions", Obj{"enabled": false}, false, 403)
	api(a, u, "predictions", Obj{"enabled": "false"}, true, 400)
	api(a, u, "predictions", Obj{"enabled": false}, true, 200)
	stop()
	stop = nil
	// Occupy the original port so the next app must use a different origin.
	listener, e := net.Listen("tcp", strings.TrimPrefix(u, "http://"))
	if e != nil {
		t.Fatal(e)
	}
	defer listener.Close()
	reopened, e := newApp(a.dir, "sessions.json")
	if e != nil {
		t.Fatal(e)
	}
	v, closeReopened := start(reopened)
	defer closeReopened()
	if v == u {
		t.Fatal("port did not change")
	}
	if api(reopened, v, "state", nil, true, 200)["predictionsEnabled"] != false {
		t.Fatal("opt-out lost")
	}
	// Even a stale frontend asking for predictions cannot bypass the opt-out.
	api(reopened, v, "prompt", Obj{"id": s.ID, "prompt": "go", "predictReplies": true}, true, 200)
	deadline := time.Now().Add(5 * time.Second)
	for {
		got, e := reopened.get(s.ID)
		if e != nil {
			t.Fatal(e)
		}
		if !got.Busy {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("prompt hung")
		}
		time.Sleep(10 * time.Millisecond)
	}
	reopened.mu.Lock()
	pending := reopened.sessions[s.ID].prediction
	reopened.mu.Unlock()
	if pending != nil || calls.Load() != 1 {
		t.Fatal(fmt.Sprintf("unexpected prediction: %v calls=%d", pending, calls.Load()))
	}
	api(reopened, v, "predictions", Obj{"enabled": true}, true, 200)
	if api(reopened, v, "state", nil, true, 200)["predictionsEnabled"] != true {
		t.Fatal("enable not saved")
	}
}
