//go:build !linux || android

package main

import "context"

func linuxSandboxAvailable() bool { return false }
func executeLinuxSandbox(ctx context.Context, t Tool, argv []string) (string, error) {
	return "", policyError("SANDBOX_UNAVAILABLE", "Linux bubblewrap is unsupported on this platform")
}
