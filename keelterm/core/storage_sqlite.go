//go:build sqlite && cgo

package main

/*
#cgo LDFLAGS: -lsqlite3
#include <sqlite3.h>
#include <stdlib.h>
static int bind_text_copy(sqlite3_stmt *s,int i,const char *p,int n){return sqlite3_bind_text(s,i,p,n,SQLITE_TRANSIENT);}
*/
import "C"
import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"unsafe"
)

type sqliteStore struct {
	path     string
	previous map[string]string
}

func (s *sqliteStore) kind() string { return "sqlite" }
func (s *sqliteStore) open() (*C.sqlite3, error) {
	p := C.CString(s.path)
	defer C.free(unsafe.Pointer(p))
	var db *C.sqlite3
	if C.sqlite3_open_v2(p, &db, C.SQLITE_OPEN_READWRITE|C.SQLITE_OPEN_CREATE|C.SQLITE_OPEN_FULLMUTEX, nil) != C.SQLITE_OK {
		e := dbErr(db)
		C.sqlite3_close(db)
		return nil, e
	}
	C.sqlite3_busy_timeout(db, 5000)
	return db, nil
}
func dbErr(db *C.sqlite3) error {
	if db == nil {
		return errors.New("sqlite open failed")
	}
	return fmt.Errorf("sqlite: %s", C.GoString(C.sqlite3_errmsg(db)))
}
func sqlExec(db *C.sqlite3, q string) error {
	p := C.CString(q)
	defer C.free(unsafe.Pointer(p))
	if C.sqlite3_exec(db, p, nil, nil, nil) != C.SQLITE_OK {
		return dbErr(db)
	}
	return nil
}
func sqlPrep(db *C.sqlite3, q string) (*C.sqlite3_stmt, error) {
	p := C.CString(q)
	defer C.free(unsafe.Pointer(p))
	var stmt *C.sqlite3_stmt
	if C.sqlite3_prepare_v2(db, p, -1, &stmt, nil) != C.SQLITE_OK {
		return nil, dbErr(db)
	}
	return stmt, nil
}
func sqlBind(stmt *C.sqlite3_stmt, i int, v string) {
	p := C.CString(v)
	defer C.free(unsafe.Pointer(p))
	C.bind_text_copy(stmt, C.int(i), p, C.int(len(v)))
}
func openSessionStore(path string) (sessionStore, error) {
	s := &sqliteStore{path: strings.TrimSuffix(path, ".json") + ".sqlite3", previous: map[string]string{}}
	_, e := os.Stat(s.path)
	fresh := errors.Is(e, os.ErrNotExist)
	if e != nil && !fresh {
		return nil, e
	}
	db, e := s.open()
	if e != nil {
		return nil, e
	}
	defer C.sqlite3_close(db)
	if e = sqlExec(db, "PRAGMA journal_mode=WAL; CREATE TABLE IF NOT EXISTS sessions(id TEXT PRIMARY KEY, payload TEXT NOT NULL); CREATE TABLE IF NOT EXISTS metadata(key TEXT PRIMARY KEY,value TEXT NOT NULL);"); e != nil {
		return nil, e
	}
	_ = os.Chmod(s.path, 0600)
	// The marker is committed with the import, including for an empty database. A crash retries import.
	st, e := sqlPrep(db, "SELECT value FROM metadata WHERE key='json_imported'")
	if e != nil {
		return nil, e
	}
	done := C.sqlite3_step(st) == C.SQLITE_ROW
	C.sqlite3_finalize(st)
	if !done {
		v, e := jsonStore(path).load()
		if e != nil {
			return nil, e
		}
		if e = s.save(v); e != nil {
			return nil, e
		}
		if e = sqlExec(db, "INSERT OR REPLACE INTO metadata VALUES('json_imported','1')"); e != nil {
			return nil, e
		}
	}
	return s, nil
}
func (s *sqliteStore) load() (map[string]*Session, error) {
	db, e := s.open()
	if e != nil {
		return nil, e
	}
	defer C.sqlite3_close(db)
	st, e := sqlPrep(db, "SELECT id,payload FROM sessions")
	if e != nil {
		return nil, e
	}
	defer C.sqlite3_finalize(st)
	v := map[string]*Session{}
	s.previous = map[string]string{}
	for {
		rc := C.sqlite3_step(st)
		if rc == C.SQLITE_DONE {
			return v, nil
		}
		if rc != C.SQLITE_ROW {
			return nil, dbErr(db)
		}
		id := C.GoString((*C.char)(unsafe.Pointer(C.sqlite3_column_text(st, 0))))
		raw := C.GoString((*C.char)(unsafe.Pointer(C.sqlite3_column_text(st, 1))))
		var ss Session
		if e = json.Unmarshal([]byte(raw), &ss); e != nil {
			return nil, e
		}
		v[id] = &ss
		s.previous[id] = raw
	}
}
func (s *sqliteStore) verifySession(id string) error {
	db, e := s.open()
	if e != nil {
		return e
	}
	defer C.sqlite3_close(db)
	st, e := sqlPrep(db, "SELECT payload FROM sessions WHERE id=?1")
	if e != nil {
		return e
	}
	defer C.sqlite3_finalize(st)
	return s.matches(db, st, id)
}
func (s *sqliteStore) matches(db *C.sqlite3, st *C.sqlite3_stmt, id string) error {
	defer C.sqlite3_reset(st)
	defer C.sqlite3_clear_bindings(st)
	sqlBind(st, 1, id)
	want, exists := s.previous[id]
	switch C.sqlite3_step(st) {
	case C.SQLITE_DONE:
		if !exists {
			return nil
		}
	case C.SQLITE_ROW:
		if exists && want == C.GoString((*C.char)(unsafe.Pointer(C.sqlite3_column_text(st, 0)))) {
			return nil
		}
	default:
		return dbErr(db)
	}
	return errors.New("session storage changed in another process; reopen the core before retrying")
}
func (s *sqliteStore) save(v map[string]*Session) error {
	db, e := s.open()
	if e != nil {
		return e
	}
	defer C.sqlite3_close(db)
	if e = sqlExec(db, "BEGIN IMMEDIATE"); e != nil {
		return e
	}
	defer sqlExec(db, "ROLLBACK")
	prior, e := sqlPrep(db, "SELECT payload FROM sessions WHERE id=?1")
	if e != nil {
		return e
	}
	defer C.sqlite3_finalize(prior)
	up, e := sqlPrep(db, "INSERT INTO sessions VALUES(?1,?2) ON CONFLICT(id) DO UPDATE SET payload=excluded.payload")
	if e != nil {
		return e
	}
	defer C.sqlite3_finalize(up)
	del, e := sqlPrep(db, "DELETE FROM sessions WHERE id=?1")
	if e != nil {
		return e
	}
	defer C.sqlite3_finalize(del)
	next := map[string]string{}
	for id, ss := range v {
		b, e := json.Marshal(ss)
		if e != nil {
			return e
		}
		raw := string(b)
		next[id] = raw
		if s.previous[id] == raw {
			continue
		}
		if e = s.matches(db, prior, id); e != nil {
			return e
		}
		sqlBind(up, 1, id)
		sqlBind(up, 2, raw)
		if C.sqlite3_step(up) != C.SQLITE_DONE {
			return dbErr(db)
		}
		C.sqlite3_reset(up)
		C.sqlite3_clear_bindings(up)
	}
	for id := range s.previous {
		if _, ok := v[id]; ok {
			continue
		}
		if e = s.matches(db, prior, id); e != nil {
			return e
		}
		sqlBind(del, 1, id)
		if C.sqlite3_step(del) != C.SQLITE_DONE {
			return dbErr(db)
		}
		C.sqlite3_reset(del)
		C.sqlite3_clear_bindings(del)
	}
	if e = sqlExec(db, "COMMIT"); e != nil {
		return e
	}
	s.previous = next
	return nil
}
