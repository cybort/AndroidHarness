//go:build androidbridge && cgo

package main

import (
	"context"
	"net/http"
	"testing"
	"time"
)

func TestBridgeTimedOutStopReleasesSlotAfterTurnDrains(t *testing.T) {
	dir := t.TempDir()
	first := startEmbedded(dir)
	if e := first["error"]; e != nil {
		t.Fatal(e)
	}
	defer stopEmbedded(time.Second)

	bridge.Lock()
	old := bridge.app
	bridge.Unlock()
	turn, cancel := context.WithCancel(context.Background())
	old.mu.Lock()
	old.running["blocked-provider"] = cancel
	old.mu.Unlock()
	defer old.end("blocked-provider")

	// A cancelled turn can be held by a provider call which does not accept
	// cancellation. The stop call must be bounded without losing the drain.
	if stop := stopEmbedded(25 * time.Millisecond); stop["stopping"] != true {
		t.Fatalf("stop during blocked create = %v", stop)
	}
	bridge.Lock()
	drained := bridge.drained
	bridge.Unlock()
	select {
	case <-turn.Done():
	case <-time.After(time.Second):
		t.Fatal("stop did not cancel old turn")
	}
	if retry := startEmbedded(dir); retry["stopping"] != true {
		t.Fatalf("start while old provider blocked = %v", retry)
	}
	old.end("blocked-provider")
	select {
	case <-drained:
	case <-time.After(time.Second):
		t.Fatal("native slot was not released automatically after the turn")
	}
	reopened := startEmbedded(dir) // intentionally no second stop
	if e := reopened["error"]; e != nil {
		t.Fatal(e)
	}
	url, token := str(reopened["url"]), str(reopened["token"])
	if token == "" || token == str(first["token"]) {
		t.Fatal("expected a new authenticated endpoint")
	}
	req, err := http.NewRequest(http.MethodGet, url+"/api/state", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{Timeout: time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reopened state status = %v", resp.Status)
	}
}
