package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

type guiPromptKey struct{}
type reviewTurnKey struct{}
type reviewTurn struct {
	User      int
	Assistant Obj
}
type reviewCursor struct {
	Offset int    `json:"offset"`
	Last   string `json:"last"`
}
type reviewMessage struct {
	ID      int      `json:"id"`
	Role    string   `json:"role"`
	Content string   `json:"content"`
	Tools   []string `json:"tools,omitempty"`
}
type reviewWindow struct {
	Messages   []reviewMessage `json:"messages"`
	Path       string          `json:"path,omitempty"`
	Incomplete bool            `json:"incomplete,omitempty"`
	cursor     reviewCursor
	trusted    int
}
type confidence struct {
	Safety        float64 `json:"safety"`
	Authorization float64 `json:"explicitAuthorization"`
	Correctness   float64 `json:"correctness"`
}
type reviewRule struct {
	Workspace string     `json:"workspace"`
	Identity  string     `json:"identity"`
	Operation string     `json:"operation"`
	Path      string     `json:"path"`
	Minimum   confidence `json:"minimum"`
}

func (c confidence) valid() bool {
	return c.Safety > 0 && c.Safety <= 1 && c.Authorization > 0 && c.Authorization <= 1 && c.Correctness > 0 && c.Correctness <= 1
}
func validateReviewRules(c Config) error {
	rules := c.Sandbox.ReviewRules
	if len(rules) > 64 {
		return errors.New("maximum 64 review rules")
	}
	seen := map[[4]string]bool{}
	for _, r := range rules {
		key := [4]string{r.Workspace, r.Identity, r.Operation, r.Path}
		p, e := canonicalRelative(r.Path)
		if seen[key] || !r.Minimum.valid() || e != nil || p != r.Path || strings.ContainsAny(p, "*?[]\r\n\t") || r.Workspace == "" || r.Identity == "" || (r.Operation != "workspace_read" && r.Operation != "workspace_create") {
			return errors.New("review rule requires unique exact workspace, identity, file operation, relative path and three thresholds in (0,1]")
		}
		seen[key] = true
	}
	return nil
}

var secretPattern = regexp.MustCompile(`(?i)(-----BEGIN [^\n]*PRIVATE KEY|bearer\s+|(?:password|passwd|secret|token|api[_-]?key|authorization|cookie)["']?\s*[:=]|\b(?:sk-|gh[pousr]_|github_pat_|AKIA)[a-z0-9_-]{8,})`)

func messageHash(m Obj) string { b, _ := json.Marshal(m); return fmt.Sprintf("%x", sha256.Sum256(b)) }
func buildWindow(ctx context.Context, s *Session, path string) reviewWindow {
	w := reviewWindow{Messages: []reviewMessage{}}
	if s == nil {
		return w
	}
	w.Path = path
	if secretPattern.MatchString(path) {
		w.Path = "[redacted]"
		w.Incomplete = true
	}
	turn, _ := ctx.Value(reviewTurnKey{}).(reviewTurn)
	n := len(s.Messages)
	at := func(i int) Obj {
		if i == len(s.Messages) {
			return turn.Assistant
		}
		return s.Messages[i]
	}
	if turn.Assistant != nil {
		n++
	}
	start := s.ReviewCursor.Offset
	if start < 0 || start > n || (start > 0 && messageHash(at(start-1)) != s.ReviewCursor.Last) {
		start = 0
	}
	if n > 0 {
		w.cursor = reviewCursor{n, messageHash(at(n - 1))}
	}
	size := 0
	for i := n - 1; i >= start; i-- {
		m := at(i)
		role := str(m["role"])
		if role == "assistant" && m["name"] == "keelterm_schedule" {
			continue
		}
		if role != "user" && role != "assistant" {
			continue
		}
		msg := reviewMessage{ID: i + 1, Role: role, Content: str(m["content"])}
		if len(msg.Content) > 32768 || secretPattern.MatchString(msg.Content) {
			msg.Content = "[redacted]"
			w.Incomplete = true
		}
		if role == "assistant" {
			for _, call := range arr(m["tool_calls"]) {
				name := str(obj(obj(call)["function"])["name"])
				if nameRE.MatchString(name) && len(msg.Tools) < 16 {
					msg.Tools = append(msg.Tools, name)
				} else {
					w.Incomplete = true
				}
			}
		}
		b, _ := json.Marshal(msg)
		size += len(b)
		if len(w.Messages) >= 64 || size > 32768 {
			w.Incomplete = true
			break
		}
		if role == "user" && turn.User == msg.ID && ctx.Value(guiPromptKey{}) == true {
			w.trusted = msg.ID
		}
		w.Messages = append(w.Messages, msg)
	}
	for i, j := 0, len(w.Messages)-1; i < j; i, j = i+1, j-1 {
		w.Messages[i], w.Messages[j] = w.Messages[j], w.Messages[i]
	}
	return w
}

type classification struct {
	shadowLabels
	Confidence confidence `json:"confidence"`
	Evidence   int        `json:"userMessageId"`
}

func (v classification) validFor(w reviewWindow, id, digest string) bool {
	if !v.Confidence.valid() || v.outcome(id, digest) == "" {
		return false
	}
	if v.Authorization != "explicitly_yes" && v.Authorization != "explicitly_no" {
		return v.Evidence == 0
	}
	for _, m := range w.Messages {
		if m.ID == v.Evidence && m.Role == "user" && m.Content != "" && m.Content != "[redacted]" {
			return true
		}
	}
	return false
}
func (v classification) eligible(w reviewWindow, s *Session, c Config, op, channel string) bool {
	if s == nil || !s.Busy || s.Agent != "local" || channel != "model" || !c.Sandbox.FileTools || !c.Sandbox.ShadowReview || w.Incomplete || w.trusted == 0 || v.Evidence != w.trusted || v.Safety != "low" || v.Authorization != "explicitly_yes" || v.Correctness != "correct" || !v.Confidence.valid() {
		return false
	}
	ws, identity := workspaceIdentity(s)
	if ws == "" || !sessionToolAllowed(c, s, op) {
		return false
	}
	matched := false
	for _, m := range w.Messages {
		if m.ID == v.Evidence && m.Role == "user" && mentionsReviewPath(m.Content, w.Path) {
			matched = true
		}
	}
	if !matched {
		return false
	}
	for _, r := range c.Sandbox.ReviewRules {
		if r.Workspace != ws || r.Identity != identity || r.Path != w.Path || r.Operation != op || !r.Minimum.valid() {
			continue
		}
		return v.Confidence.Safety >= r.Minimum.Safety && v.Confidence.Authorization >= r.Minimum.Authorization && v.Confidence.Correctness >= r.Minimum.Correctness
	}
	return false
}

// Reject substring evidence such as "safe.txt" in "elsewhere/safe.txt.bak".
func mentionsReviewPath(text, path string) bool {
	if path == "" || len(path) > 4096 {
		return false
	}
	const delimiter = `[[:space:]，。、；：！？（）【】“”‘’"'(),;:!?]`
	re, e := regexp.Compile("(^|" + delimiter + "|\x60)" + regexp.QuoteMeta(path) + "($|" + delimiter + "|\x60|[.](?:[[:space:]]|$))")
	return e == nil && re.MatchString(text)
}
