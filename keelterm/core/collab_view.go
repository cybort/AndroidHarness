package main

import (
	"encoding/json"
	"errors"
	"fmt"

	"keelterm/collab"
)

const (
	collabToolOutputLimit = 128 << 10
	// Leave room for response keys, participant and continuation operations.
	collabViewPageBudget = collabToolOutputLimit - 4096
	collabViewPageSize   = 32
)

type collabToolOperation struct {
	collab.Operation
	Collection string `json:"collection,omitempty"`
	After      string `json:"after,omitempty"`
}

type collabViewCursor struct {
	Kind       string `json:"kind"`
	Collection string `json:"collection"`
	After      string `json:"after,omitempty"`
	Revision   uint64 `json:"revision,omitempty"`
}

func (a *App) collabRoomToolViewLocked(j *collab.Journal, room, caller string, op collabToolOperation) (Obj, error) {
	collections := []string{"inbox", "tasks", "runs", "handoffs", "workflowRuns"}
	hasCollection := false
	for _, name := range collections {
		hasCollection = hasCollection || name == op.Collection
	}
	if (op.Collection != "" && !hasCollection) ||
		(op.After != "" && (op.Collection == "" || op.Collection == "inbox")) ||
		(op.Revision != 0 && op.Collection != "" && op.Collection != "inbox") {
		return nil, errors.New("invalid view collection or cursor")
	}

	budget := collabViewPageBudget
	if op.Collection == "" {
		budget /= len(collections)
	}
	out := Obj{"participant": caller}
	next := map[string]collabViewCursor{}
	for _, name := range collections {
		if op.Collection != "" && op.Collection != name {
			continue
		}
		cursor := collabViewCursor{Kind: "view", Collection: name, After: op.After, Revision: op.Revision}
		// Legacy view revision is the inbox's last seen sequence, not a
		// cursor for any other collection.
		if name != "inbox" {
			cursor.Revision = 0
		}
		var page []json.RawMessage
		var more bool
		var err error
		switch name {
		case "inbox":
			var rows []collab.Envelope
			rows, err = j.Inbox(caller, cursor.Revision, collabViewPageSize+1)
			if err == nil {
				page, more, err = collabViewPage(rows, budget)
				if len(page) > 0 {
					cursor.Revision = rows[len(page)-1].Sequence
				}
			}
		case "tasks":
			rows, e := j.Tasks(caller)
			page, more, err = collabViewRecords(rows, e, budget, &cursor, func(v collab.Task) string { return v.ID })
		case "runs":
			rows, e := j.Runs(caller)
			a.annotateRunsLocked(room, rows)
			page, more, err = collabViewRecords(rows, e, budget, &cursor, func(v collab.RunRecord) string { return v.MessageID })
		case "handoffs":
			rows, e := j.Handoffs(caller)
			page, more, err = collabViewRecords(rows, e, budget, &cursor, func(v collab.HandoffRecord) string { return v.MessageID })
		case "workflowRuns":
			rows, e := j.WorkflowRuns(caller)
			a.annotateWorkflowsLocked(room, rows)
			page, more, err = collabViewRecords(rows, e, budget, &cursor, func(v collab.WorkflowRun) string { return v.ID })
		}
		if err != nil {
			return nil, err
		}
		out[name] = page
		if more {
			if len(page) == 0 && op.Collection != "" {
				// Fail explicitly if a future record schema outgrows the
				// single-collection budget; never emit a looping cursor.
				return nil, fmt.Errorf("collaboration %s record exceeds output limit", name)
			}
			next[name] = cursor
		}
	}
	if len(next) > 0 {
		out["next"] = next
	}
	return out, nil
}

func collabViewRecords[T any](rows []T, err error, budget int, cursor *collabViewCursor, id func(T) string) ([]json.RawMessage, bool, error) {
	if err != nil {
		return nil, false, err
	}
	if cursor.After != "" {
		i := 0
		for ; i < len(rows) && id(rows[i]) != cursor.After; i++ {
		}
		if i == len(rows) {
			return nil, false, errors.New("view cursor unavailable")
		}
		rows = rows[i+1:]
	}
	page, more, err := collabViewPage(rows, budget)
	if len(page) > 0 {
		cursor.After = id(rows[len(page)-1])
	}
	return page, more, err
}

// Budget the JSON bytes, including escaping, before building the outer object.
// Records are kept intact; a larger record may require a dedicated page.
func collabViewPage[T any](rows []T, budget int) ([]json.RawMessage, bool, error) {
	page := []json.RawMessage{}
	spent := 2 // Brackets.
	for _, row := range rows {
		if len(page) == collabViewPageSize {
			return page, true, nil
		}
		encoded, err := json.Marshal(row)
		if err != nil {
			return nil, false, err
		}
		n := len(encoded)
		if len(page) > 0 {
			n++ // Comma.
		}
		if spent+n > budget {
			return page, true, nil
		}
		spent += n
		page = append(page, encoded)
	}
	return page, false, nil
}
