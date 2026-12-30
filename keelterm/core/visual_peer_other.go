//go:build !linux && !darwin && !windows

package main

import (
	"errors"
	"os/exec"
)

func configureVisualPeer(cmd *exec.Cmd) {}
func bindVisualPeer(cmd *exec.Cmd) (kill, reap func(), err error) {
	return nil, nil, errors.New("session-owned visual MCP process isolation unavailable on this platform")
}
