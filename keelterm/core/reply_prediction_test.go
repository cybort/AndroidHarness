package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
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
