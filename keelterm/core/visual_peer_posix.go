//go:build linux || darwin

package main

import (
	"os/exec"
	"syscall"
)

func configureVisualPeer(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }
func bindVisualPeer(cmd *exec.Cmd) (kill, reap func(), err error) {
	pid := cmd.Process.Pid
	return func() { _ = syscall.Kill(-pid, syscall.SIGKILL) }, func() {}, nil
}
