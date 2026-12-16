package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"keelterm/collab"
)

func liveRoomFile(entry os.DirEntry) bool {
	return entry.Type().IsRegular() && strings.HasSuffix(entry.Name(), ".json") &&
		roomIDPattern.MatchString(strings.TrimSuffix(entry.Name(), ".json"))
}

func liveRoomCount(entries []os.DirEntry) int {
	count := 0
	for _, e := range entries {
		if liveRoomFile(e) {
			count++
		}
	}
	return count
}

func (a *App) archivedRoomPath(id string) string {
	return filepath.Join(a.collaborationDir(), "archive", id+".json")
}

// Shared callers hold a.mu. Removing an entry must not leave a stale tail
// reference; pending input can refer to a participant session.
func (a *App) dropPendingCollabLocked(match func(pendingCollab) bool) {
	pending := a.collabPending
	kept := pending[:0]
	for _, q := range pending {
		if !match(q) {
			kept = append(kept, q)
		}
	}
	clear(pending[len(kept):])
	a.collabPending = kept
}

// Operator-only archive: never silently delete a journal or reuse its ID.
// A running job must finish persisting its terminal record before the move.
func (a *App) archiveRoom(id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !roomIDPattern.MatchString(id) {
		return errors.New("invalid room ID")
	}
	for _, job := range a.collabActive {
		if job.Room == id {
			return errors.New("pause the room and wait for active work to finish before archiving")
		}
	}
	if a.collabWorkflow != nil && a.collabWorkflow.Room == id {
		return errors.New("pause the room and wait for active work to finish before archiving")
	}

	src := filepath.Join(a.collaborationDir(), id+".json")
	j, e := collab.OpenJournal(src)
	if e != nil {
		return e
	}
	if j.Definition().ID != id {
		return errors.New("room identity mismatch")
	}
	if !j.Paused() && a.validateRoomLocked(j.Definition()) == nil {
		return errors.New("pause the room before archiving")
	}
	dst := a.archivedRoomPath(id)
	if e = os.MkdirAll(filepath.Dir(dst), 0700); e != nil {
		return e
	}
	if _, e = os.Lstat(dst); e == nil {
		return errors.New("room archive already exists")
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	}
	if e = os.Rename(src, dst); e != nil {
		return e
	}
	a.dropPendingCollabLocked(func(q pendingCollab) bool { return q.Room == id })
	for key, scope := range a.collabScopes {
		if scope.Room == id {
			delete(a.collabScopes, key)
		}
	}
	a.signal()
	return nil
}
