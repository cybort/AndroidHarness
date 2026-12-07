package main

import (
	"encoding/json"
	"errors"
	"os"
)

type sessionStore interface {
	load() (map[string]*Session, error)
	save(map[string]*Session) error
	kind() string
}
type jsonStore string

func (s jsonStore) kind() string { return "json" }
func (s jsonStore) load() (map[string]*Session, error) {
	v := map[string]*Session{}
	b, e := os.ReadFile(string(s))
	if errors.Is(e, os.ErrNotExist) {
		return v, nil
	}
	if e != nil {
		return nil, e
	}
	e = json.Unmarshal(b, &v)
	if v == nil {
		v = map[string]*Session{}
	}
	return v, e
}
func (s jsonStore) save(v map[string]*Session) error { return writeJSON(string(s), v) }
