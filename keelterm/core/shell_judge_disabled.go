//go:build !wazero

package main

import "errors"

func judgeShell(string, [][]string) error {
	return errors.New("shell AST parser unavailable in compatibility build")
}
