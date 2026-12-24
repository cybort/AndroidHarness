package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGUIConfigRejectsStaleSave(t *testing.T) {
	a := appTest(t)
	ready := make(chan string, 1)
	done := make(chan error, 1)
	go func() { done <- a.serveGUIContext(t.Context(), 0, true, func(s string) { ready <- s }) }()
	var url string
	select {
	case url = <-ready:
	case err := <-done:
		t.Fatal(err)
	case <-time.After(5 * time.Second):
		t.Fatal("startup timeout")
	}
	t.Cleanup(func() {
		if err := <-done; err != nil {
			t.Error(err)
		}
	})

	save := func(c Config, want int) {
		t.Helper()
		body, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url+"/api/config", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+a.token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var reply struct{ Error string }
		if err := json.NewDecoder(res.Body).Decode(&reply); err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != want {
			t.Fatalf("revision %d: got HTTP %d (%s), want %d; workspaces: %v", c.PolicyRevision, res.StatusCode, reply.Error, want, a.config().Workspaces)
		}
		if want == http.StatusConflict && !strings.Contains(reply.Error, "reload") {
			t.Fatalf("missing recovery instructions: %q", reply.Error)
		}
	}

	first, second := a.config(), a.config()
	first.Workspaces = []Workspace{{ID: "project", Name: "Project", Root: t.TempDir()}}
	second.Identities = []Identity{{ID: "engineer", Name: "Engineer", Revision: 1}}
	save(first, http.StatusOK)
	save(second, http.StatusConflict)
	fresh := a.config()
	if fresh.PolicyRevision != 1 || len(fresh.Workspaces) != 1 || fresh.Workspaces[0].ID != "project" {
		t.Fatalf("lost first save: %+v", fresh.Workspaces)
	}
	fresh.Identities = second.Identities
	save(fresh, http.StatusOK)
	fresh.Workspaces = nil
	save(fresh, http.StatusConflict)
	data, err := os.ReadFile(filepath.Join(a.dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	var stored Config
	if err := json.Unmarshal(data, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.PolicyRevision != 2 || len(stored.Workspaces) != 1 || len(stored.Identities) != 1 {
		t.Fatal("expected both edits on disk after retry")
	}
}
