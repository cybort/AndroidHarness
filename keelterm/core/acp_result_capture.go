package main

import "strings"

// acpResultCapture is armed only for a sent session/prompt, after session
// setup (including any transcript replay) has replied. The scanner, not a
// snapshot of local session history, defines the ordered update boundaries.
// While armed its mutable state is accessed only under the peer mutex.
type acpResultCapture struct {
	rpcID, sessionID   string
	version            int
	active, terminal   bool
	accepted, disarmed bool
	text               strings.Builder
	result             string // published only when the owning call has returned
}

func (c *acpResultCapture) update(params Obj) {
	if c.terminal || str(params["sessionId"]) != c.sessionID {
		return
	}
	u := obj(params["update"])
	switch str(u["sessionUpdate"]) {
	case "state_update":
		if c.version != 2 {
			return
		}
		switch str(u["state"]) {
		case "running", "requires_action":
			c.active = true
		case "idle":
			if c.active {
				c.terminal = true
			}
		case "unknown":
			c.terminal = true
			c.text.Reset()
		}
	case "agent_message_chunk":
		if c.version == 1 || c.active {
			c.appendBlock(obj(u["content"]))
		}
	case "agent_message":
		if c.version == 1 || c.active {
			for _, block := range arr(u["content"]) {
				c.appendBlock(obj(block))
			}
		}
	}
}

func (c *acpResultCapture) appendBlock(block Obj) {
	if str(block["type"]) != "text" {
		return
	}
	text := str(block["text"])
	if n := 16384 - c.text.Len(); len(text) > n {
		text = text[:n]
	}
	c.text.WriteString(text)
}

func (c *acpResultCapture) reply(v RPC) {
	if string(v.ID) != c.rpcID {
		return
	}
	c.accepted = v.Error == nil && (c.version == 1 || str(obj(v.Result)["messageId"]) != "")
	if c.version == 1 {
		c.terminal = true
	}
}

func (c *acpResultCapture) finish() {
	c.disarmed = true
	if c.accepted && c.terminal {
		c.result = strings.ToValidUTF8(c.text.String(), "")
	}
}
