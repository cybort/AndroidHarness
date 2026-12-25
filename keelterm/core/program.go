package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const programTool = "run_program"
const programLimit = 16

func programDefinition() Obj {
	step := Obj{"type": "object", "required": []any{"tool"}, "additionalProperties": false, "properties": Obj{
		"tool":     Obj{"type": "string"},
		"args":     Obj{"type": "object", "description": "Literal tool arguments"},
		"from":     Obj{"type": "object", "additionalProperties": Obj{"type": "integer", "minimum": 1}, "description": "Map string argument names to prior step numbers (1-based)"},
		"each":     Obj{"type": "string", "description": "One key in from to iterate over nonempty lines, joining results with newline"},
		"contains": Obj{"type": "string", "description": "Keep only output lines containing this literal substring"},
	}}
	return Obj{"name": programTool, "description": "Chain up to 16 calls locally. Only the last output is returned. Stops on error without rollback. Use platform_info, workspace_read/create, sandbox_https_get or registered wazero/linux-bwrap tools or trusted native commands (host access when enabled, stdout only). Example: [{\"tool\":\"workspace_read\",\"args\":{\"path\":\"log.txt\"},\"contains\":\"ERROR\"},{\"tool\":\"workspace_create\",\"args\":{\"path\":\"errors.txt\"},\"from\":{\"content\":1}}] in steps.",
		"inputSchema": Obj{"type": "object", "required": []any{"steps"}, "additionalProperties": false, "properties": Obj{"steps": Obj{"type": "array", "minItems": 1, "maxItems": programLimit, "items": step}}}}
}

type programStep struct {
	tool           string
	args           Obj
	from           map[string]int
	each, contains string
}

// Resolve the entire tool list before allowing any side effects. References
// can only populate string arguments, never tool names or more instructions.
func compileProgram(args Obj, schemas map[string]Obj) ([]programStep, error) {
	raw := arr(args["steps"])
	b, err := json.Marshal(args)
	if err != nil || len(b) > 32768 || len(args) != 1 || len(raw) < 1 || len(raw) > programLimit {
		return nil, errors.New("expected 1..16 steps within 32 KiB")
	}
	var plan []programStep
	for i, v := range raw {
		d := obj(v)
		p := programStep{tool: str(d["tool"]), args: clone(obj(d["args"])), from: map[string]int{}, each: str(d["each"]), contains: str(d["contains"])}
		schema, ok := schemas[p.tool]
		if !ok || p.tool == programTool {
			return nil, fmt.Errorf("step %d: unavailable program tool", i+1)
		}
		for k, val := range d {
			valid := false
			switch k {
			case "tool", "each", "contains":
				_, valid = val.(string)
			case "args", "from":
				_, valid = val.(Obj)
			}
			if !valid {
				return nil, fmt.Errorf("step %d: invalid field", i+1)
			}
		}
		// Validate literal arguments and required keys now. Dynamic enum values
		// are checked by the ordinary tool dispatcher after substitution.
		props := clone(obj(schema["properties"]))
		for key, val := range obj(d["from"]) {
			n, number := val.(float64)
			_, duplicate := p.args[key]
			if !number || n != float64(int(n)) || n < 1 || n > float64(i) || duplicate || obj(props[key])["type"] != "string" {
				return nil, fmt.Errorf("step %d: invalid reference", i+1)
			}
			p.from[key] = int(n) - 1
			p.args[key] = ""
			delete(obj(props[key]), "enum")
		}
		if _, ok := p.from[p.each]; p.each != "" && !ok {
			return nil, fmt.Errorf("step %d: each must name a reference", i+1)
		}
		if err := checkArgs(Obj{"properties": props, "required": schema["required"]}, p.args); err != nil {
			return nil, fmt.Errorf("step %d: %w", i+1, err)
		}
		plan = append(plan, p)
	}
	return plan, nil
}

func executeProgram(ctx context.Context, plan []programStep, call func(string, Obj) (string, error)) (string, error) {
	outputs := make([]string, len(plan))
	remaining, bytesLeft := programLimit, 256<<10
	for i, p := range plan {
		args := clone(p.args)
		for k, j := range p.from {
			args[k] = outputs[j]
		}
		items := []string{""}
		if p.each != "" {
			items = nil
			for _, line := range strings.Split(str(args[p.each]), "\n") {
				if line = strings.TrimSuffix(line, "\r"); line != "" {
					items = append(items, line)
				}
			}
		}
		if len(items) > remaining {
			return "", fmt.Errorf("step %d exceeds remaining call budget", i+1)
		}
		var parts []string
		for j, item := range items {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			if p.each != "" {
				args[p.each] = item
			}
			size := 0
			for key := range p.from {
				size += len(str(args[key]))
			}
			if size > 128<<10 {
				return "", fmt.Errorf("step %d: expanded arguments too large", i+1)
			}
			data, err := json.Marshal(args)
			if err != nil || len(data) > 128<<10 {
				return "", fmt.Errorf("step %d: expanded arguments too large", i+1)
			}
			remaining--
			out, err := call(p.tool, args)
			if err != nil {
				return "", fmt.Errorf("step %d (%s), call %d failed, earlier effects may remain: %w", i+1, p.tool, j+1, err)
			}
			bytesLeft -= len(out)
			if bytesLeft < 0 || strings.HasSuffix(out, "\n[output truncated]") {
				return "", fmt.Errorf("step %d: excessive or truncated output", i+1)
			}
			if p.contains == "" {
				parts = append(parts, out)
			} else {
				for _, line := range strings.Split(out, "\n") {
					if strings.Contains(line, p.contains) {
						parts = append(parts, line)
					}
				}
			}
		}
		outputs[i] = strings.Join(parts, "\n")
	}
	result := outputs[len(outputs)-1]
	if len(result) > 64<<10 {
		return "", errors.New("final output exceeds 64 KiB, use contains")
	}
	return result, ctx.Err()
}

// Program commands pass stdout as data. Keep diagnostic text out of arguments.
type programStdoutKey struct{}

func (a *App) runProgram(parent context.Context, s *Session, c Config, args Obj, channel string) (string, error) {
	ctx, cancel := context.WithTimeout(parent, 3*time.Minute)
	defer cancel()
	scope := bindToolContext(s, c)
	schemas := map[string]Obj{}
	for _, d := range append(toolDefs(c, channel), a.extraToolDefs(c)...) {
		name := str(d["name"])
		backend := toolBackend(c, name)
		// GUI discovery also returns tools marked unavailable.
		if backend == "native" && !c.Sandbox.TrustedNative || d["available"] == false {
			continue
		}
		switch backend {
		case "builtin", "capability-broker", "linux-bwrap", "wazero", "native":
			if sessionToolAllowed(c, s, name) {
				schemas[name] = obj(d["inputSchema"])
			}
		}
	}
	plan, err := compileProgram(args, schemas)
	if err != nil {
		return "", err
	}
	guard := func() error {
		live, e := a.checkToolContext(ctx, scope)
		if e != nil {
			return e
		}
		if policyDigest(live) != policyDigest(c) {
			return policyError("POLICY_DENIED", "program policy changed")
		}
		return nil
	}
	return executeProgram(ctx, plan, func(name string, input Obj) (out string, e error) {
		defer func() { a.auditCall(s.ID, name, channel, toolBackend(c, name), input, c, e) }()
		if e = guard(); e != nil {
			return "", e
		}
		if !sessionToolAllowed(c, s, name) || !sessionToolAllowed(c, s, programTool) {
			return "", policyError("POLICY_DENIED", "program access revoked")
		}
		if isSandboxBuiltin(name) {
			out, e = a.invokeSandbox(ctx, s, c, name, input, channel)
		} else {
			var child context.Context
			child, e = a.prepareSnapshot(ctx, s, c, name, channel)
			if e == nil {
				e = guard()
			}
			if e == nil {
				child = context.WithValue(child, programStdoutKey{}, true)
				out, e = execTool(child, c, name, input, s.Cwd, channel)
			}
		}
		if err := guard(); err != nil {
			return "", err
		}
		return out, e
	})
}
