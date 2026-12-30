package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestProgramDataFlow(t *testing.T) {
	schemas := map[string]Obj{"list": {}, "echo": {"properties": Obj{"text": Obj{"type": "string"}}, "required": []any{"text"}}}
	args := Obj{"steps": []any{Obj{"tool": "list", "contains": "keep"}, Obj{"tool": "echo", "from": Obj{"text": float64(1)}, "each": "text"}}}
	plan, err := compileProgram(args, schemas)
	if err != nil {
		t.Fatal(err)
	}
	run := func(ctx context.Context, lines string, fail bool) (string, error) {
		return executeProgram(ctx, plan, func(name string, in Obj) (string, error) {
			if name == "list" {
				return lines, nil
			}
			if fail {
				return "private", errors.New("denied")
			}
			return "[" + str(in["text"]) + "]", nil
		})
	}
	if got, e := run(context.Background(), "skip\nkeep A\r\nkeep $(foo)\n", false); e != nil || got != "[keep A]\n[keep $(foo)]" {
		t.Fatal(got, e)
	}
	if got, e := run(context.Background(), "skip", false); e != nil || got != "" {
		t.Fatal(got, e)
	}
	for _, s := range []string{strings.Repeat("keep\n", 16), strings.Repeat("x", 256<<10) + "x", "keep\n[output truncated]"} {
		if _, e := run(context.Background(), s, false); e == nil {
			t.Fatal("accepted excessive output")
		}
	}
	if got, e := run(context.Background(), "keep\nkeep", true); got != "" || e == nil || !strings.Contains(e.Error(), "call 1 failed") {
		t.Fatal(got, e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	_, err = executeProgram(ctx, plan, func(string, Obj) (string, error) { calls++; cancel(); return "keep", nil })
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatal(err, calls)
	}
	for _, bad := range []Obj{{"tool": "echo"}, {"tool": "echo", "from": Obj{"text": float64(2)}}, {"tool": "echo", "args": Obj{"text": "a"}, "from": Obj{"text": float64(1)}}, {"tool": "list", "each": "x"}, {"tool": "list", "shell": "echo"}} {
		if _, e := compileProgram(Obj{"steps": []any{Obj{"tool": "list"}, bad}}, schemas); e == nil {
			t.Fatal(bad)
		}
	}
}

func TestProgramPolicy(t *testing.T) {
	a := appTest(t)
	s, e := a.create(a.dir, "local", "program", nil)
	if e != nil {
		t.Fatal(e)
	}
	first := Obj{"tool": "platform_info"}
	args := Obj{"steps": []any{first, first}}
	invoke := func(c Config, ch string) (string, error) {
		return a.invokeSandbox(context.Background(), s, c, programTool, args, ch)
	}
	c := a.config()
	if _, e = invoke(c, "model"); e == nil {
		t.Fatal("enabled by default")
	}
	c.Sandbox.ProgrammaticToolCalling = true
	c.Sandbox.TrustedNative = false
	c.Tools = []Tool{{Name: "host", Command: "echo", Enabled: true, AllowModel: true, Schema: Obj{"type": "object"}}}
	if e = a.saveConfig(c); e != nil {
		t.Fatal(e)
	}
	c = a.config()
	if _, e = invoke(c, "mcp"); e == nil {
		t.Fatal("MCP accepted")
	}
	for _, tool := range []string{"host", programTool, collabToolName, "missing", "workspace_create"} {
		args["steps"] = []any{first, Obj{"tool": tool}}
		if _, e = invoke(c, "model"); e == nil || len(a.auditList()) != 0 {
			t.Fatal(tool, e)
		}
	}
	args["steps"] = []any{first, first}
	for _, ch := range []string{"model", "gui"} {
		if out, e := invoke(c, ch); e != nil || out == "" {
			t.Fatal(out, e)
		}
	}
	if len(a.auditList()) != 4 {
		t.Fatal(a.auditList())
	}
	next := clone(c)
	next.Sandbox.ProgrammaticToolCalling = false
	if e = a.saveConfig(next); e != nil {
		t.Fatal(e)
	}
	if _, e = invoke(c, "model"); e == nil {
		t.Fatal("stale policy")
	}
}

func TestProgramWASI(t *testing.T) {
	if !wasmAvailable() || os.Getenv("KEEL_WASI_FIXTURE") == "" {
		t.Skip("requires WASI guest")
	}
	b, e := os.ReadFile(os.Getenv("KEEL_WASI_FIXTURE"))
	if e != nil {
		t.Fatal(e)
	}
	a := appTest(t)
	s, e := a.create(a.dir, "local", "program", nil)
	if e != nil {
		t.Fatal(e)
	}
	q := testWasmTool(b)
	q.Timeout = 20
	q.Schema = Obj{"type": "object", "properties": Obj{"text": Obj{"type": "string"}}}
	if e = a.importModule(q, b); e != nil {
		t.Fatal(e)
	}
	c := a.config()
	c.Sandbox.ProgrammaticToolCalling = true
	c.Tools[0].Enabled = true
	if e = a.saveConfig(c); e != nil {
		t.Fatal(e)
	}
	args := Obj{"steps": []any{Obj{"tool": q.Name, "args": Obj{"text": "one"}}, Obj{"tool": q.Name, "from": Obj{"text": float64(1)}}}}
	run := func() (string, error) {
		return a.invokeSandbox(context.Background(), s, a.config(), programTool, args, "model")
	}
	if _, e = run(); e == nil {
		t.Fatal("model bypassed allowModel")
	}
	c = a.config()
	c.Tools[0].AllowModel = true
	if e = a.saveConfig(c); e != nil {
		t.Fatal(e)
	}
	if got, e := run(); e != nil || got != `WASI:{"text":"WASI:{\"text\":\"one\"}\n"}`+"\n" {
		t.Fatal(got, e)
	}
}

func TestProgramSingleModelReply(t *testing.T) {
	a := appTest(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body Obj
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		messages := arr(body["messages"])
		if len(messages) == 2 {
			advertised := false
			for _, v := range arr(body["tools"]) {
				if obj(obj(v)["function"])["name"] == programTool {
					advertised = true
				}
			}
			if !advertised {
				t.Error("missing program definition")
			}
			fn := Obj{"name": programTool, "arguments": `{"steps":[{"tool":"platform_info"},{"tool":"platform_info","contains":"nothing-matches"}]}`}
			write(w, Obj{"choices": []Obj{{"message": Obj{"tool_calls": []Obj{{"id": "chain", "type": "function", "function": fn}}}}}})
			return
		}
		if len(messages) != 4 || obj(messages[3])["tool_call_id"] != "chain" || obj(messages[3])["content"] != "" {
			t.Errorf("unexpected history: %v", messages)
		}
		write(w, Obj{"choices": []Obj{{"message": Obj{"content": "done"}}}})
	}))
	defer server.Close()
	c := a.config()
	c.Model = Model{server.URL, "mock", ""}
	c.Sandbox.ProgrammaticToolCalling = true
	if e := a.saveConfig(c); e != nil {
		t.Fatal(e)
	}
	s, e := a.create(a.dir, "local", "test", nil)
	if e != nil {
		t.Fatal(e)
	}
	if e = a.localTurn(context.Background(), s, "run", false); e != nil {
		t.Fatal(e)
	}
	if log := a.auditList(); len(log) != 3 || log[2].Tool != programTool || log[2].Decision != "completed" {
		t.Fatal(log)
	}
}

// Reuse the test executable so native integration also runs without a POSIX shell.
func TestProgramNativeChild(t *testing.T) {
	if len(os.Args) < 3 || os.Args[len(os.Args)-3] != "--" {
		return
	}
	mode, value := os.Args[len(os.Args)-2], os.Args[len(os.Args)-1]
	fmt.Fprintln(os.Stderr, "diagnostic")
	if mode == "fail" {
		os.Exit(7)
	}
	fmt.Printf("%s[%s]", mode, value)
	os.Exit(0)
}

func TestProgramNative(t *testing.T) {
	a := appTest(t)
	s, e := a.create(a.dir, "local", "native", nil)
	if e != nil {
		t.Fatal(e)
	}
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	tool := func(name string) Tool {
		return Tool{Name: name, Backend: "native", Command: exe, Args: []string{"-test.run=^TestProgramNativeChild$", "--", name, "{{value}}"}, Enabled: true, AllowModel: true, Schema: Obj{"type": "object", "properties": Obj{"value": Obj{"type": "string"}}, "required": []any{"value"}}}
	}
	c := a.config()
	c.Sandbox.ProgrammaticToolCalling = true
	c.Sandbox.TrustedNative = false
	c.Tools = []Tool{tool("first"), tool("second"), tool("fail")}
	save := func() {
		t.Helper()
		if e := a.saveConfig(c); e != nil {
			t.Fatal(e)
		}
		c = a.config()
	}
	save()
	first := Obj{"tool": "first", "args": Obj{"value": "a b; $(literal)"}}
	second := Obj{"tool": "second", "from": Obj{"value": float64(1)}}
	args := Obj{"steps": []any{first, second}}
	run := func(channel string) (string, error) {
		return a.invokeSandbox(context.Background(), s, c, programTool, args, channel)
	}
	for _, ch := range []string{"model", "gui"} {
		if _, e := run(ch); e == nil || len(a.auditList()) != 0 {
			t.Fatal("global switch bypass", ch, e)
		}
	}
	c.Sandbox.TrustedNative = true
	c.Tools[1].AllowModel = false
	save()
	if _, e := run("model"); e == nil || len(a.auditList()) != 0 {
		t.Fatal("later tool not checked before execution")
	}
	c.Tools[1].AllowModel = true
	save()
	for _, ch := range []string{"model", "gui"} {
		if got, e := run(ch); e != nil || got != "second[first[a b; $(literal)]]" {
			t.Fatal(ch, got, e)
		}
	}
	if log := a.auditList(); len(log) != 4 || log[0].Backend != "native" || log[3].Channel != "gui" {
		t.Fatal(log)
	}
	first["tool"] = "fail"
	if got, e := run("model"); e == nil || got != "" || len(a.auditList()) != 5 {
		t.Fatal("expected stop on nonzero exit", got, e)
	}
}
