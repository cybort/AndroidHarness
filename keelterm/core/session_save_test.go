package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func sessionAPI(t *testing.T, a *App) func(string, Obj, int) Obj {
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan string, 1)
	done := make(chan error, 1)
	go func() { done <- a.serveGUIContext(ctx, 0, true, func(url string) { ready <- url }) }()
	var url string
	select {
	case url = <-ready:
	case err := <-done:
		cancel()
		t.Fatal("GUI exited during startup:", err)
	}
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	client := http.Client{Timeout: 5 * time.Second}
	return func(path string, body Obj, want int) Obj {
		t.Helper()
		b, _ := json.Marshal(body)
		method := "POST"
		if body == nil {
			method = "GET"
			b = nil
		}
		req, err := http.NewRequest(method, url+"/api/"+path, bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+a.token)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("%s: got %d, want %d", path, res.StatusCode, want)
		}
		var v Obj
		if err := json.NewDecoder(res.Body).Decode(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func TestSessionSaveRollback(t *testing.T) {
	a := appTest(t)
	store := jsonStore(a.store)
	a.db = store
	create := func(title string) string {
		t.Helper()
		s, err := a.create(a.dir, "local", title, nil)
		if err != nil {
			t.Fatal(err)
		}
		return s.ID
	}
	first, second := create("A"), create("B")
	run, stop := context.WithCancel(context.Background())
	defer stop()
	a.scheduleActive = &scheduledRun{sid: second, cancel: stop}
	predictionCtx, cancelPrediction := context.WithCancel(context.Background())
	defer cancelPrediction()
	a.sessions[second].prediction = &replyPrediction{cancel: cancelPrediction}
	// A directory as the save target fails even when running as root.
	a.db = jsonStore(a.dir)

	post := sessionAPI(t, a)
	rename := Obj{"id": first, "title": "Changed"}
	remove := Obj{"id": second}
	post("rename", rename, 400)
	post("delete", remove, 400)
	if predictionCtx.Err() != nil {
		t.Error("failed delete canceled prediction")
	}
	if run.Err() != nil {
		t.Error("failed delete canceled scheduled run")
	}
	check := func(where string, sessions map[string]*Session, id, want string) {
		t.Helper()
		if s := sessions[id]; s == nil {
			t.Errorf("%s: missing %s", where, want)
		} else if s.Title != want {
			t.Errorf("%s: got %s, want %s", where, s.Title, want)
		}
	}
	a.mu.Lock()
	check("live", a.sessions, first, "A")
	check("live", a.sessions, second, "B")
	a.db = store
	a.mu.Unlock()
	third := create("C")
	saved, err := store.load()
	if err != nil {
		t.Fatal(err)
	}
	check("disk", saved, first, "A")
	check("disk", saved, second, "B")
	check("disk", saved, third, "C")

	post("rename", rename, 200)
	post("delete", remove, 200)
	if predictionCtx.Err() == nil {
		t.Error("successful delete did not cancel prediction")
	}
	if run.Err() == nil {
		t.Error("successful delete did not cancel scheduled run")
	}
	saved, err = store.load()
	if err != nil {
		t.Fatal(err)
	}
	check("retry", saved, first, "Changed")
	if saved[second] != nil {
		t.Error("successful delete left B on disk")
	}
}

func TestPromptSave(t *testing.T) {
	for _, name := range []string{"initial", "response"} {
		late := name == "response"
		t.Run(name, func(t *testing.T) {
			a := appTest(t)
			store := jsonStore(a.store)
			setStore := func(db sessionStore) { a.mu.Lock(); a.db = db; a.mu.Unlock() }
			setStore(store)
			var calls atomic.Int32
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var req Obj
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(arr(req["messages"])) != 2 {
					t.Error("expected system and one user message", req)
				}
				if late {
					setStore(jsonStore(a.dir))
				}
				write(w, Obj{"choices": []Obj{{"message": Obj{"role": "assistant", "content": "reply"}}}})
			}))
			defer model.Close()
			c := a.config()
			c.Model = Model{model.URL, "mock", ""}
			if err := a.saveConfig(c); err != nil {
				t.Fatal(err)
			}
			s, err := a.create(a.dir, "local", "test", nil)
			if err != nil {
				t.Fatal(err)
			}
			api := sessionAPI(t, a)
			p := Obj{"id": s.ID, "prompt": "draft"}
			if !late {
				setStore(jsonStore(a.dir))
				api("prompt", p, 400)
				live, _ := a.get(s.ID)
				if live.Busy || live.Updated != s.Updated || len(live.Events)+len(live.Messages) != 0 || calls.Load() != 0 {
					t.Fatal("failed submission changed session", live)
				}
				setStore(store)
			}
			api("prompt", p, 200)
			deadline := time.Now().Add(5 * time.Second)
			for {
				live, _ := a.get(s.ID)
				if !live.Busy {
					if len(live.Messages) != 2 || live.Messages[1]["content"] != "reply" {
						t.Fatal(live.Messages)
					}
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("turn stuck")
				}
				time.Sleep(time.Millisecond)
			}
			if late {
				saved, err := store.load()
				if err != nil || saved[s.ID] == nil || len(saved[s.ID].Messages) != 1 || saved[s.ID].Messages[0]["content"] != "draft" {
					t.Fatal("missing durable prompt", err, saved)
				}
				if api("state", nil, 200)["savePending"] != true {
					t.Fatal("missing save warning")
				}
				api("retry-save", Obj{}, 400)
				if api("state", nil, 200)["savePending"] != true {
					t.Fatal("failed retry cleared warning")
				}
				setStore(store)
				api("retry-save", Obj{}, 200)
			}
			saved, err := store.load()
			if err != nil {
				t.Fatal(err)
			}
			got := saved[s.ID]
			if got == nil || got.Busy || len(got.Events) != 2 || len(got.Messages) != 2 {
				t.Fatalf("unexpected saved session: %+v", got)
			}
			for i, want := range []string{"draft", "reply"} {
				if got.Events[i].Text != want || got.Messages[i]["content"] != want {
					t.Fatalf("history[%d]: %v / %v", i, got.Events[i], got.Messages[i])
				}
			}
			if calls.Load() != 1 || api("state", nil, 200)["savePending"] != false {
				t.Fatalf("want one call and no warning, calls=%d", calls.Load())
			}
			t.Logf("reopened: %s → %s; model calls: %d", got.Events[0].Text, got.Events[1].Text, calls.Load())
		})
	}
}
