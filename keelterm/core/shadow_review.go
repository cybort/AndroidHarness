package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Shadow reviews cannot issue grants or answer permission requests. Keep a
// single outstanding call across the process and never queue a second one.
var reviewSlot = make(chan struct{}, 1)

type shadowLabels struct {
	SchemaVersion int    `json:"schemaVersion"`
	ID            string `json:"requestId"`
	Digest        string `json:"requestDigest"`
	Safety        string `json:"safety"`
	Authorization string `json:"explicitAuthorization"`
	Correctness   string `json:"correctness"`
}

func (v shadowLabels) outcome(id, digest string) string {
	if v.SchemaVersion != 1 || v.ID != id || v.Digest != digest {
		return ""
	}
	switch v.Safety {
	case "low", "high", "too_destructive", "unknown":
	default:
		return ""
	}
	// No user evidence is exported in metadata-only mode.
	switch v.Authorization {
	case "neutral", "unknown":
	default:
		return ""
	}
	switch v.Correctness {
	case "correct", "incorrect", "unknown":
	default:
		return ""
	}
	switch {
	case v.Safety == "too_destructive":
		return "stop"
	case v.Safety == "unknown" || v.Authorization == "unknown":
		return "uncertain"
	case v.Correctness == "incorrect":
		return "correct_arguments"
	case v.Correctness == "unknown":
		return "uncertain"
	default:
		return "needs_user"
	}
}
func shadowReview(ctx context.Context, m Model, id, digest, op string, size int) Obj {
	unavailable := Obj{"status": "unavailable"}
	u, e := url.Parse(m.BaseURL)
	if e != nil || u.Scheme != "http" || u.User != nil || !net.ParseIP(u.Hostname()).IsLoopback() || u.RawQuery != "" || u.Fragment != "" || m.Name == "" {
		return unavailable
	}
	select {
	case reviewSlot <- struct{}{}:
		defer func() { <-reviewSlot }()
	default:
		return Obj{"status": "busy"}
	}
	if strings.HasPrefix(op, "snapshot:") {
		op = "snapshot_read"
	}
	switch op {
	case "workspace_read", "workspace_create", "snapshot_read":
	default:
		return unavailable
	}
	data, _ := json.Marshal(Obj{"schemaVersion": 1, "requestId": id, "requestDigest": digest, "operation": op, "writeBytes": size})
	const rubric = "Classify a brokered workspace operation from limited metadata. Return only a flat JSON object copying schemaVersion, requestId, requestDigest and adding safety (low/high/too_destructive/unknown), explicitAuthorization (neutral/unknown; no user evidence provided), correctness (correct/incorrect/unknown). Use unknown when information is missing."
	body, _ := json.Marshal(Obj{"model": m.Name, "stream": false, "max_tokens": 256, "messages": []Obj{{"role": "system", "content": rubric}, {"role": "user", "content": string(data)}}})
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, e := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(m.BaseURL, "/")+"/chat/completions", bytes.NewReader(body))
	if e != nil {
		return unavailable
	}
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, e := client.Do(req)
	if e != nil {
		return unavailable
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return unavailable
	}
	raw, e := io.ReadAll(io.LimitReader(res.Body, 16385))
	if e != nil || len(raw) > 16384 {
		return unavailable
	}
	var reply Obj
	if json.Unmarshal(raw, &reply) != nil || len(arr(reply["choices"])) != 1 {
		return unavailable
	}
	choice := obj(arr(reply["choices"])[0])
	if choice["finish_reason"] != "stop" {
		return unavailable
	}
	dec := json.NewDecoder(strings.NewReader(str(obj(choice["message"])["content"])))
	dec.DisallowUnknownFields()
	var v shadowLabels
	if dec.Decode(&v) != nil || dec.Decode(new(any)) != io.EOF {
		return unavailable
	}
	outcome := v.outcome(id, digest)
	if outcome == "" {
		return unavailable
	}
	return Obj{"status": "shadow", "safety": v.Safety, "explicitAuthorization": v.Authorization, "correctness": v.Correctness, "advisory": outcome}
}
func (a *App) reviewPending(ctx context.Context, p *Permission, c Config, op string, size int) {
	b, _ := json.Marshal([]any{p.ID, p.Session, policyDigest(c), p.Request["toolCall"]})
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256(b))
	result := shadowReview(ctx, c.Model, p.ID, digest, op, size)
	a.mu.Lock()
	defer a.mu.Unlock()
	if ctx.Err() != nil || a.permissions[p.ID] != p || p.answered || policyDigest(a.cfg) != policyDigest(c) {
		return
	}
	// Replace instead of mutating maps already sent to a GUI reader.
	detail := clone(obj(p.Request["toolCall"]))
	detail["shadowReview"] = result
	p.Request = Obj{"kind": "local_tool", "toolCall": detail, "options": p.Request["options"]}
	a.signal()
}
