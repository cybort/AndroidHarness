package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

// Read SSE frames, including multi-line data and CRLF. A frame is bounded.
func readSSE(r io.Reader, fn func(string) error) error {
	s := bufio.NewScanner(r)
	s.Buffer(make([]byte, 4096), 8<<20)
	var parts []string
	size := 0
	flush := func() error {
		if len(parts) == 0 {
			return nil
		}
		v := strings.Join(parts, "\n")
		parts = nil
		size = 0
		return fn(v)
	}
	for s.Scan() {
		line := s.Text()
		if line == "" {
			if e := flush(); e != nil {
				return e
			}
			continue
		}
		if strings.HasPrefix(line, "data:") {
			v := strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " ")
			size += len(v) + 1
			if size > 8<<20 {
				return errors.New("SSE frame too large")
			}
			parts = append(parts, v)
		}
	}
	if e := s.Err(); e != nil {
		return e
	}
	return flush()
}

var errTokenLimit = errors.New("model reached output token limit")
var errStreamDone = errors.New("stream done")

func modelResponse(res *http.Response, emit func(string, string)) (Obj, bool, error) {
	return readModelResponse(res, emit, false)
}

func readModelResponse(res *http.Response, emit func(string, string), scheduled bool) (Obj, bool, error) {
	defer res.Body.Close()
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		return nil, false, fmt.Errorf("model HTTP %d: %.500s", res.StatusCode, b)
	}
	if !strings.Contains(res.Header.Get("Content-Type"), "text/event-stream") {
		var response Obj
		if e := json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&response); e != nil {
			return nil, false, e
		}
		choices := arr(response["choices"])
		if len(choices) == 0 {
			return nil, false, errors.New("no model choices")
		}
		m := obj(obj(choices[0])["message"])
		if len(m) == 0 {
			return nil, false, errors.New("missing model message")
		}
		if obj(choices[0])["finish_reason"] == "length" {
			return m, false, errTokenLimit
		}
		return m, false, nil
	}
	var content, reason, buf, reasonBuf strings.Builder
	calls := map[int]Obj{}
	acceptedFinish := false
	limited := false
	finished := false
	last := time.Now()
	total := 0
	flush := func() {
		if buf.Len() > 0 {
			emit("assistant_chunk", buf.String())
			buf.Reset()
		}
		if reasonBuf.Len() > 0 {
			emit("reasoning_chunk", reasonBuf.String())
			reasonBuf.Reset()
		}
		last = time.Now()
	}
	e := readSSE(res.Body, func(frame string) error {
		if frame == "[DONE]" {
			finished = true
			return errStreamDone
		}
		total += len(frame)
		if total > 32<<20 {
			return errors.New("model stream too large")
		}
		var v Obj
		if e := json.Unmarshal([]byte(frame), &v); e != nil {
			return e
		}
		if v["error"] != nil {
			return fmt.Errorf("model stream error: %v", v["error"])
		}
		choices := arr(v["choices"])
		if len(choices) == 0 {
			return nil
		}
		choice := obj(choices[0])
		if scheduled {
			if len(choices) != 1 || acceptedFinish {
				return errors.New("ambiguous scheduled stream")
			}
			if reason := choice["finish_reason"]; reason != nil && reason != "" {
				if reason != "stop" && reason != "tool_calls" {
					return errors.New("incomplete scheduled stream")
				}
				acceptedFinish = true
			}
		}
		limited = limited || choice["finish_reason"] == "length"
		d := obj(choice["delta"])
		if str(choice["finish_reason"]) != "" {
			finished = true
		}
		t := str(d["content"])
		content.WriteString(t)
		buf.WriteString(t)
		r := str(d["reasoning_content"])
		if r == "" {
			r = str(d["reasoning"])
		}
		reason.WriteString(r)
		reasonBuf.WriteString(r)
		for _, v := range arr(d["tool_calls"]) {
			x := obj(v)
			i, ok := x["index"].(float64)
			if !ok || i < 0 || i > 1024 || i != float64(int(i)) {
				return errors.New("invalid tool call index")
			}
			c := calls[int(i)]
			if c == nil {
				c = Obj{"type": "function", "function": Obj{"name": "", "arguments": ""}}
				calls[int(i)] = c
			}
			if id := str(x["id"]); id != "" {
				c["id"] = id
			}
			f := obj(c["function"])
			df := obj(x["function"])
			f["name"] = str(f["name"]) + str(df["name"])
			f["arguments"] = str(f["arguments"]) + str(df["arguments"])
		}
		if time.Since(last) > 40*time.Millisecond || buf.Len()+reasonBuf.Len() > 512 {
			flush()
		}
		return nil
	})
	flush()
	if e != nil && !errors.Is(e, errStreamDone) {
		return nil, true, e
	}
	if !finished || scheduled && !acceptedFinish {
		return nil, true, errors.New("model stream interrupted before finish")
	}
	m := Obj{"role": "assistant", "content": content.String()}
	if reason.Len() > 0 {
		m["reasoning_content"] = reason.String()
	}
	if limited {
		return m, true, errTokenLimit
	}
	if len(calls) > 0 {
		keys := []int{}
		for k := range calls {
			keys = append(keys, k)
		}
		sort.Ints(keys)
		xs := []any{}
		for _, k := range keys {
			c := calls[k]
			if str(c["id"]) == "" || str(obj(c["function"])["name"]) == "" {
				return nil, true, errors.New("incomplete streamed tool call")
			}
			xs = append(xs, c)
		}
		m["tool_calls"] = xs
	}
	return m, true, nil
}

// Authenticated, resumable session event feed. Reconnect with the last next cursor.
func (a *App) eventsHTTP(w http.ResponseWriter, r *http.Request) {
	f, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "stream unavailable", 500)
		return
	}
	sid := r.URL.Query().Get("id")
	cursor := 0
	fmt.Sscanf(r.URL.Query().Get("cursor"), "%d", &cursor)
	if cursor < 0 {
		cursor = 0
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(200)
	f.Flush()
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		a.mu.Lock()
		rev := a.revision
		changed := a.changed
		var data Obj
		if sid != "" {
			s := a.sessions[sid]
			if s == nil {
				data = Obj{"deleted": true}
			} else {
				if cursor > len(s.Events) {
					cursor = 0
				}
				data = Obj{"id": sid, "cursor": cursor, "next": len(s.Events), "events": clone(s.Events[cursor:]), "busy": s.Busy, "title": s.Title}
				cursor = len(s.Events)
			}
		} else {
			data = Obj{"revision": rev}
		}
		a.mu.Unlock()
		b, _ := json.Marshal(data)
		if _, e := fmt.Fprintf(w, "id: %d\nevent: update\ndata: %s\n\n", rev, b); e != nil {
			return
		}
		f.Flush()
		if data["deleted"] == true {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-changed:
		case <-tick.C:
			if _, e := fmt.Fprint(w, ": heartbeat\n\n"); e != nil {
				return
			}
			f.Flush()
		}
	}
}
