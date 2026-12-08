//go:build !linux || android || !wazero

package main

import "errors"

func fileBrokerAvailable() bool { return false }
func workspaceRootID(root string) (string, error) {
	return "", errors.New("descriptor-based file sandbox unavailable on this build")
}
func sandboxFile(root, rootID, path, op, content string) (string, error) {
	return "", errors.New("descriptor-based file sandbox unavailable on this build")
}
