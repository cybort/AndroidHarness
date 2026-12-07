package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// Backend selection is solely from the locally registered tool definition.
// A guest, MCP caller or model can supply arguments, never an executor ID.
func (t Tool) backend() string {
	if t.Backend == "" {
		return "native"
	}
	return t.Backend
}

func validateToolBackend(t Tool) error {
	switch t.backend() {
	case "native":
		if t.Command == "" || strings.Contains(t.Command, "{{") || t.WASM != nil {
			return errors.New("native tool requires a fixed command and no wasm configuration")
		}
	case "wazero":
		if t.Command != "" {
			return errors.New("wazero tool must not specify a native command")
		}
		if t.Timeout < 0 || t.Timeout > 30 {
			return errors.New("wazero timeoutSeconds must be 0..30")
		}
		return validateWASM(t.WASM)
	default:
		return fmt.Errorf("unknown execution backend %q", t.Backend)
	}
	return nil
}

func executeRegistered(ctx context.Context, t Tool, argv []string, args Obj, cwd string) (string, error) {
	if err := validateToolBackend(t); err != nil {
		return "", err
	}
	n := t.Timeout
	if n <= 0 || n > 300 {
		n = 30
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(n)*time.Second)
	defer cancel()
	switch t.backend() {
	case "native":
		return executeNative(ctx, t, argv, cwd)
	case "wazero":
		return executeWASM(ctx, t, argv, args)
	default:
		return "", errors.New("execution backend unavailable")
	}
}

func executeNative(ctx context.Context, t Tool, argv []string, cwd string) (string, error) {
	cmd := exec.CommandContext(ctx, t.Command, argv...)
	cmd.Dir = cwd
	cmd.Env = cleanEnv()
	cmd.WaitDelay = 2 * time.Second
	out, errout := &capped{n: 256 * 1024}, &capped{n: 64 * 1024}
	cmd.Stdout = out
	cmd.Stderr = errout
	err := cmd.Run()
	v := out.String()
	if errout.b.Len() > 0 {
		v += "\n[stderr]\n" + errout.String()
	}
	if ctx.Err() != nil {
		return v, ctx.Err()
	}
	return v, err
}

func backendStatus() Obj {
	return Obj{"native": Obj{"available": true, "isolation": "trusted-host"}, "wazero": Obj{"available": wasmAvailable(), "isolation": "wasm-in-process", "runtime": "wazero v1.12.0 / interpreter / WASI Preview 1", "hostFilesystem": false, "hostNetwork": false, "hostEnvironment": false, "maxConcurrent": 2}}
}
func toolBackend(c Config, name string) string {
	if name == "platform_info" {
		return "builtin"
	}
	for _, t := range c.Tools {
		if t.Name == name {
			return t.backend()
		}
	}
	return "unknown"
}
