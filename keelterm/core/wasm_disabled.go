//go:build !wazero

package main

import (
	"context"
	"io"
)

func wasmAvailable() bool { return false }
func runWASM(context.Context, []byte, uint32, []string, []byte, io.Writer, io.Writer) error {
	return errWASMUnavailable
}
