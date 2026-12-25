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
	case "native", "linux-bwrap":
		if len(t.ShellAllow) > 128 {
			return errors.New("shell allowlist too large")
		}
		for _, r := range t.ShellAllow {
			if len(r) == 0 || len(r) > 64 {
				return errors.New("invalid shell allowlist entry")
			}
		}
		if t.Command == "" || strings.Contains(t.Command, "{{") || t.WASM != nil {
			return errors.New("native tool requires a fixed command and no wasm configuration")
		}
	case "wazero":
		if t.Command != "" || len(t.ShellAllow) > 0 {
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
	// The explicitly enabled trusted-native path preserves the original CLI
	// semantics, including arbitrary registered shell dialects and scripts.
	// The Judge is mandatory for isolated shell tools, opt-in for trusted native.
	if t.backend() == "linux-bwrap" || (t.backend() == "native" && len(t.ShellAllow) > 0) {
		if e := commandJudge(t, argv); e != nil {
			return "", policyError("REVIEW_CORRECTNESS", e.Error()+"; use a registered structured tool or a supported literal shell script")
		}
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
	case "linux-bwrap":
		return executeLinuxSandbox(ctx, t, argv)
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
	return runCappedCommand(ctx, cmd)
}
func runCappedCommand(ctx context.Context, cmd *exec.Cmd) (string, error) {
	cmd.WaitDelay = 2 * time.Second
	out, errout := &capped{n: 256 * 1024}, &capped{n: 64 * 1024}
	cmd.Stdout = out
	cmd.Stderr = errout
	err := cmd.Run()
	v := out.String()
	if errout.b.Len() > 0 && ctx.Value(programStdoutKey{}) != true {
		v += "\n[stderr]\n" + errout.String()
	}
	if ctx.Err() != nil {
		return v, ctx.Err()
	}
	return v, err
}

func (a *App) backendStatus() Obj {
	return Obj{"android-saf": Obj{"available": a.saf != nil, "isolation": "user-selected folder plus tool approval"}, "linux-bwrap": Obj{"available": linuxSandboxAvailable(), "isolation": "linux-namespaces-no-workspace", "probe": "binary presence only; launch can fail"}, "fileBroker": Obj{"available": fileBrokerAvailable(), "isolation": "openat2 descriptor containment"}, "native": Obj{"available": true, "isolation": "trusted-host"}, "wazero": Obj{"available": wasmAvailable(), "isolation": "wasm-in-process", "runtime": "wazero v1.12.0 / interpreter / WASI Preview 1", "hostFilesystem": false, "hostNetwork": false, "hostEnvironment": false, "maxConcurrent": 2}}
}
func toolBackend(c Config, name string) string {
	if name == collabToolName {
		return "collaboration"
	}
	if isSandboxBuiltin(name) {
		return "capability-broker"
	}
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

var launchProbeSlot = make(chan struct{}, 1)

// Operator-only. Exercise the actual mount and namespace setup with no
// caller-controlled command, session data or credentials. Never run on polling.
func probeLinuxLaunch(parent context.Context) string {
	if !linuxSandboxAvailable() {
		return "unsupported"
	}
	select {
	case launchProbeSlot <- struct{}{}:
		defer func() { <-launchProbeSlot }()
	default:
		return "busy"
	}
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	_, e := executeLinuxSandbox(ctx, Tool{Command: "/usr/bin/true", Backend: "linux-bwrap"}, nil)
	if e != nil {
		return "failed"
	}
	return "started"
}
