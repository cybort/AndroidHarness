package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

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
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	client := http.Client{Timeout: 5 * time.Second}
	post := func(path string, body Obj, want int) {
		t.Helper()
		b, _ := json.Marshal(body)
		req, err := http.NewRequest("POST", url+"/api/"+path, bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+a.token)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("%s: got %d, want %d", path, res.StatusCode, want)
		}
	}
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
