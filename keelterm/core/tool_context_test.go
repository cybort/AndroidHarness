package main

import (
	"context"
	"testing"
)

func TestACPConnectionsCannotReplaceToolContext(t *testing.T) {
	a := appTest(t)
	s, err := a.create(a.dir, "local", "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.claimACPSession(s.ID, "conn-a", []string{"mcp-a"}); err != nil {
		t.Fatal(err)
	}
	if err := a.claimACPSession(s.ID, "conn-b", []string{"mcp-b"}); err == nil {
		t.Fatal("foreign connection replaced tool registry")
	}
	if _, err := a.beginACPSession(s.ID, "conn-b"); err == nil {
		t.Fatal("foreign connection launched tool turn")
	}
	if _, err := a.begin(s.ID); err == nil {
		t.Fatal("ordinary turn entered owned session")
	}
	live, _ := a.get(s.ID)
	scope := bindToolContext(live, a.config())
	if _, err := a.checkToolContext(context.Background(), scope); err != nil {
		t.Fatal(err)
	}
	a.releaseACPSession(s.ID, "conn-b")
	if err := a.claimACPSession(s.ID, "conn-b", []string{"mcp-b"}); err == nil {
		t.Fatal("foreign connection released owner")
	}
	a.releaseACPSession(s.ID, "conn-a")
	if err := a.claimACPSession(s.ID, "conn-b", []string{"mcp-b"}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.checkToolContext(context.Background(), scope); err == nil {
		t.Fatal("stale request retained prior registry")
	}
}

func TestToolContextRejectsStaleRegistryAndCancellation(t *testing.T) {
	a := appTest(t)
	s, err := a.create(a.dir, "local", "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	c := a.config()
	scope := bindToolContext(s, c)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.checkToolContext(ctx, scope); err == nil {
		t.Fatal("cancelled tool context accepted")
	}
	c.Sandbox.AllowRemoteMCP = !c.Sandbox.AllowRemoteMCP
	if err := a.saveConfig(c); err != nil {
		t.Fatal(err)
	}
	if _, err := a.checkToolContext(context.Background(), scope); err == nil {
		t.Fatal("stale registry accepted")
	}
}
