package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Compact redacted audit. Deliberately stores no tool arguments, stdout, URLs,
// credential values, or raw user/reviewer text. Local admin can alter this log.
type SandboxAudit struct {
	Review         Obj    `json:"review,omitempty"`
	ID             string `json:"id"`
	Session        string `json:"session,omitempty"`
	Tool           string `json:"tool"`
	Channel        string `json:"channel"`
	Backend        string `json:"backend"`
	Decision       string `json:"decision"`
	RequestDigest  string `json:"requestDigest"`
	PolicyRevision uint64 `json:"policyRevision"`
	At             string `json:"at"`
}

func (a *App) auditCall(sid, name, channel, backend string, args Obj, c Config, err error) {
	d := "completed"
	if err != nil {
		d = "error_or_partial"
		for _, code := range []string{"POLICY_DENIED", "SANDBOX_UNAVAILABLE", "REVIEW_CORRECTNESS", "REVIEW_NEEDS_USER"} {
			if strings.HasPrefix(err.Error(), code+":") {
				d = code
				break
			}
		}
	}
	b, _ := json.Marshal(args)
	v := SandboxAudit{ID: uid(), Session: sid, Tool: name, Channel: channel, Backend: backend, Decision: d, RequestDigest: fmt.Sprintf("%x", sha256.Sum256(b)), PolicyRevision: c.PolicyRevision, At: time.Now().Format(time.RFC3339Nano)}
	a.mu.Lock()
	defer a.mu.Unlock()
	_ = a.appendAuditLocked(v)
}
func (a *App) appendAuditLocked(v SandboxAudit) error {
	a.audit = append(a.audit, v)
	if len(a.audit) > 512 {
		a.audit = append([]SandboxAudit{}, a.audit[len(a.audit)-512:]...)
	}
	if e := writeJSON(filepath.Join(a.dir, "sandbox-audit-"+filepath.Base(a.store)), a.audit); e != nil {
		fmt.Fprintln(os.Stderr, "sandbox audit write failed:", e)
		return e
	}
	a.signal()
	return nil
}
func (a *App) auditList() []SandboxAudit { a.mu.Lock(); defer a.mu.Unlock(); return clone(a.audit) }
func (a *App) loadAudit() error {
	b, e := os.ReadFile(filepath.Join(a.dir, "sandbox-audit-"+filepath.Base(a.store)))
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return e
	}
	if e = json.Unmarshal(b, &a.audit); e != nil {
		return e
	}
	if len(a.audit) > 512 {
		a.audit = a.audit[len(a.audit)-512:]
	}
	return nil
}
