//go:build linux && !android

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func linuxSandboxAvailable() bool { _, e := os.Stat("/usr/bin/bwrap"); return e == nil }

// Deliberately no workspace mount, host HOME, host network, or inherited env.
// This first adapter is for registered bounded commands in a scratch directory.
func executeLinuxSandbox(ctx context.Context, t Tool, argv []string) (string, error) {
	if !linuxSandboxAvailable() {
		return "", policyError("SANDBOX_UNAVAILABLE", "bubblewrap not installed at /usr/bin/bwrap")
	}
	p, e := filepath.EvalSymlinks(t.Command)
	if e != nil || !filepath.IsAbs(t.Command) || !strings.HasPrefix(p, "/usr/bin/") {
		return "", errors.New("sandbox command must resolve under /usr/bin")
	}
	args := []string{"--unshare-all", "--unshare-net", "--unshare-pid", "--cap-drop", "ALL", "--die-with-parent", "--new-session", "--clearenv", "--ro-bind", "/usr", "/usr", "--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp", "--dir", "/work", "--chdir", "/work", "--setenv", "PATH", "/usr/bin", "--setenv", "HOME", "/work", "--setenv", "TMPDIR", "/tmp"}
	for _, v := range []string{"/lib", "/lib64", "/bin", "/sbin"} {
		if _, e := os.Stat(v); e == nil {
			args = append(args, "--ro-bind", v, v)
		}
	}
	args = append(args, "--", p)
	args = append(args, argv...)
	cmd := exec.CommandContext(ctx, "/usr/bin/bwrap", args...)
	cmd.Env = []string{}
	return runCappedCommand(ctx, cmd)
}
