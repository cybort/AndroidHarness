//go:build !sqlite || !cgo

package main

import (
	"errors"
	"os"
	"strings"
)

func openSessionStore(path string) (sessionStore, error) {
	p := strings.TrimSuffix(path, ".json") + ".sqlite3"
	if _, e := os.Stat(p); e == nil {
		return nil, errors.New("SQLite database exists; use SQLite-enabled build (refusing stale JSON fallback)")
	} else if !errors.Is(e, os.ErrNotExist) {
		return nil, e
	}
	return jsonStore(path), nil
}
