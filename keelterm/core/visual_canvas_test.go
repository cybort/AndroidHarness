package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const testView = "12345678-1234-4123-8123-123456789abc"
const testFrame1 = "a2345678-1234-4123-8123-123456789abc"
const testFrame2 = "b2345678-1234-4123-8123-123456789abc"

func testPixels(w, h int) *image.RGBA {
	p := image.NewRGBA(image.Rect(0, 0, w, h))
	r := rand.New(rand.NewSource(17))
	for i := 0; i < len(p.Pix); i += 4 {
		p.Pix[i], p.Pix[i+1], p.Pix[i+2], p.Pix[i+3] = byte(r.Intn(256)), byte(r.Intn(256)), byte(r.Intn(256)), 255
	}
	return p
}

func visualTestBlock(p image.Image) Obj {
	var b bytes.Buffer
	if err := png.Encode(&b, p); err != nil {
		panic(err)
	}
	return Obj{"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(b.Bytes())}
}

func visualTestResponse(p *image.RGBA, frame string, base any, kind string, extra Obj, tiles ...image.Image) Obj {
	h, _ := visualDigest(p)
	meta := Obj{"visual_protocol": 1, "format": "png", "view_id": testView, "frame": frame, "base": base, "kind": kind,
		"size": []int{p.Rect.Dx(), p.Rect.Dy()}, "viewport": []int{p.Rect.Dx(), p.Rect.Dy()}, "region": []int{0, 0, p.Rect.Dx(), p.Rect.Dy()}, "pixel_sha256": h,
		"stable": false, "stable_wait_timed_out": true, "stable_for_ms": 50}
	if kind == "full" {
		meta["rect"] = []int{0, 0, p.Rect.Dx(), p.Rect.Dy()}
	}
	for k, v := range extra {
		meta[k] = v
	}
	raw, _ := json.Marshal(meta)
	content := []Obj{{"type": "text", "text": string(raw)}}
	for _, tile := range tiles {
		content = append(content, visualTestBlock(tile))
	}
	return clone(Obj{"content": content})
}

func TestVisualCanvasAtomicMotion(t *testing.T) {
	p := testPixels(8, 6)
	initial := visualTestResponse(p, testFrame1, nil, "full", nil, p)
	f, _, err := composeVisual(initial, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(p.Pix, f.pix.Pix) {
		t.Fatal("full mismatch")
	}
	expected := image.NewRGBA(p.Bounds())
	copy(expected.Pix, p.Pix)
	// Deliberately overwrite a source before reading from it in the next copy.
	draw.Draw(expected, image.Rect(2, 0, 6, 3), p, image.Pt(0, 0), draw.Src)
	draw.Draw(expected, image.Rect(0, 0, 4, 3), p, image.Pt(2, 0), draw.Src)
	tile := image.NewRGBA(image.Rect(0, 0, 2, 2))
	draw.Draw(tile, tile.Bounds(), image.NewUniform(color.RGBA{10, 20, 30, 255}), image.Point{}, draw.Src)
	draw.Draw(expected, image.Rect(3, 2, 5, 4), tile, image.Point{}, draw.Src)
	extra := Obj{"copies": []Obj{{"src": []int{0, 0}, "dst": []int{2, 0, 4, 3}}, {"src": []int{2, 0}, "dst": []int{0, 0, 4, 3}}},
		"patches": []Obj{{"index": 0, "rect": []int{3, 2, 2, 2}}}}
	next := visualTestResponse(expected, testFrame2, testFrame1, "motion", extra, tile)
	n, summary, err := composeVisual(next, f)
	if err != nil || !bytes.Equal(n.pix.Pix, expected.Pix) || summary["stable_wait_timed_out"] != true {
		t.Fatal("motion mismatch", err)
	}
	if !bytes.Equal(f.pix.Pix, p.Pix) {
		t.Fatal("modified immutable reference")
	}
	_, _, err = composeVisual(visualTestResponse(expected, testFrame2, testFrame2, "unchanged", nil), n)
	if err != nil {
		t.Fatal("unchanged", err)
	}
	for _, tc := range []struct {
		name   string
		mutate Obj
		blocks []image.Image
	}{
		{"wrong_base", Obj{"base": testFrame2}, []image.Image{tile}},
		{"wrong_view", Obj{"view_id": testFrame2}, []image.Image{tile}},
		{"wrong_hash", Obj{"pixel_sha256": strings.Repeat("0", 64)}, []image.Image{tile}},
		{"wrong_rect", Obj{"patches": []Obj{{"index": 0, "rect": []int{7, 5, 2, 2}}}}, []image.Image{tile}},
		{"wrong_index", Obj{"patches": []Obj{{"index": 2, "rect": []int{3, 2, 2, 2}}}}, []image.Image{tile}},
		{"missing_tile", nil, nil},
		{"wrong_tile_size", nil, []image.Image{p}},
		{"too_large", Obj{"size": []int{4096, 4096}}, []image.Image{tile}},
		{"wrong_region", Obj{"region": []int{1, 0, 7, 6}}, []image.Image{tile}},
		{"non_array", Obj{"copies": "bad"}, []image.Image{tile}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := clone(extra)
			for k, v := range tc.mutate {
				m[k] = v
			}
			if _, _, err := composeVisual(visualTestResponse(expected, testFrame2, testFrame1, "motion", m, tc.blocks...), f); err == nil {
				t.Fatal("bad update accepted")
			}
			if !bytes.Equal(f.pix.Pix, p.Pix) {
				t.Fatal("failed update changed reference")
			}
		})
	}
}

func TestVisualCanvasScopeAndFence(t *testing.T) {
	a := appTest(t)
	s, _ := a.create(a.dir, "local", "one", nil)
	other, _ := a.create(a.dir, "local", "two", nil)
	scope := bindToolContext(s, a.config())
	key := visualKey{s.ID, "tb"}
	f, _, e := composeVisual(visualTestResponse(testPixels(2, 2), testFrame1, nil, "full", nil, testPixels(2, 2)), nil)
	if e != nil {
		t.Fatal(e)
	}
	f.token = uid()
	ctx := context.Background()
	if e = a.acceptVisual(ctx, scope, key, 0, nil, f); e != nil {
		t.Fatal(e)
	}
	if ref, e := a.visualReference(ctx, bindToolContext(other, a.config()), visualKey{other.ID, "tb"}); ref != nil || e != nil {
		t.Fatal("cross-session reference", e)
	}
	a.visualServerOperation("tb", s.ID, true)
	if _, e := a.visualReference(ctx, scope, key); e == nil {
		t.Fatal("reference visible during producer action")
	}
	a.visualServerOperation("tb", s.ID, false)
	if ref, e := a.visualReference(ctx, scope, key); ref != f || e != nil {
		t.Fatal("allowed same-session prior reference lost", e)
	}
	ob := &visualObservation{token: f.token, key: key, tool: "browser_visual", callID: "call"}
	if _, attached, e := a.visualWireMessages(ctx, scope, nil, ob); e != nil || !attached {
		t.Fatal("initial wire observation", e)
	}
	a.visualServerOperation("tb", "", true)
	a.visualServerOperation("tb", "", false)
	if _, e := a.guardVisualDispatch(ctx, scope, ob); e == nil {
		t.Fatal("prepared image sent after concurrent GUI invalidation")
	}
	if e = a.acceptVisual(ctx, scope, key, 0, f, f); e == nil {
		t.Fatal("stale update committed")
	}
	if ref, e := a.visualReference(ctx, scope, key); ref != nil || e != nil {
		t.Fatal("GUI invalidation failed", e)
	}
	f.timer = nil
	if e = a.acceptVisual(ctx, scope, key, a.visualServerEpoch("tb"), nil, f); e != nil {
		t.Fatal(e)
	}
	a.mu.Lock()
	f.expiry = time.Now().Add(-time.Second)
	a.mu.Unlock()
	if ref, e := a.visualReference(ctx, scope, key); ref != nil || e != nil {
		t.Fatal("expired frame accepted", e)
	}
	if e = a.acceptVisual(ctx, scope, key, a.visualServerEpoch("tb"), nil, f); e != nil {
		t.Fatal(e)
	}
	c := a.config()
	c.Sandbox.TrustedPeers = !c.Sandbox.TrustedPeers
	if e = a.saveConfig(c); e != nil {
		t.Fatal(e)
	}
	if _, e := a.visualReference(ctx, scope, key); e == nil {
		t.Fatal("revoked scope accepted")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.visualFrames) != 0 {
		t.Fatal("config did not clear references")
	}
}

func TestVisualCanvasHTTPModelLoop(t *testing.T) {
	a := appTest(t)
	p := testPixels(384, 384) // incompressible PNG > legacy 256KiB output cap
	q := image.NewRGBA(p.Bounds())
	copy(q.Pix, p.Pix)
	tile := image.NewRGBA(image.Rect(0, 0, 16, 16))
	draw.Draw(tile, tile.Bounds(), image.NewUniform(color.RGBA{255, 0, 1, 255}), image.Point{}, draw.Src)
	draw.Draw(q, image.Rect(3, 4, 19, 20), tile, image.Point{}, draw.Src)
	full := visualTestResponse(p, testFrame1, nil, "full", nil, p)
	patch := visualTestResponse(q, testFrame2, testFrame1, "patch", Obj{"rect": []int{3, 4, 16, 16}}, tile)
	unchanged := visualTestResponse(q, testFrame2, testFrame2, "unchanged", nil)
	raw, _ := json.Marshal(full)
	if len(raw) < 256<<10 {
		t.Fatal("fixture too small")
	}
	var mu sync.Mutex
	captures, actions, requests, ocrs := 0, 0, 0, 0
	mcp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		var req RPC
		_ = json.NewDecoder(r.Body).Decode(&req)
		var result Obj
		switch req.Method {
		case "server/discover":
			_ = json.NewEncoder(w).Encode(RPC{Version: "2.0", ID: req.ID, Error: &RPCError{-32601, "legacy"}})
			return
		case "initialize":
			result = Obj{"protocolVersion": "2025-11-25", "capabilities": Obj{"tools": Obj{}}}
		case "notifications/initialized":
			w.WriteHeader(202)
			return
		case "tools/list":
			result = Obj{"tools": []Obj{
				{"name": "browser_visual", "inputSchema": Obj{"type": "object", "properties": Obj{"canvas_protocol": Obj{"anyOf": []Obj{{"const": 1, "type": "integer"}, {"type": "null"}}}, "base": Obj{"type": "string"}, "motion": Obj{"type": "boolean"}, "max_width": Obj{"type": "integer"}, "source": Obj{"type": "string"}}, "required": []string{"source", "base", "motion", "canvas_protocol"}}},
				{"name": "browser_mouse", "inputSchema": Obj{"type": "object", "properties": Obj{"x": Obj{"type": "number"}, "visual_frame": Obj{"type": "string"}, "view_id": Obj{"type": "string"}}, "required": []string{"x"}}},
				{"name": "browser_ocr", "inputSchema": Obj{"type": "object", "properties": Obj{"frame": Obj{"type": "string"}, "view_id": Obj{"type": "string"}}, "required": []string{"frame", "view_id"}}},
			}}
		case "tools/call":
			args := obj(req.Params["arguments"])
			if req.Params["name"] == "browser_mouse" {
				actions++
				result = Obj{"content": []Obj{{"type": "text", "text": "mouse ok"}}}
				break
			}
			if req.Params["name"] == "browser_ocr" {
				ocrs++
				if args["frame"] != testFrame2 || args["view_id"] != testView {
					t.Error("wrong OCR identity")
				}
				hash, _ := visualDigest(q)
				meta := Obj{"frame": testFrame2, "view_id": testView, "pixel_sha256": hash, "region": []int{0, 0, 384, 384}, "viewport": []int{384, 384}, "size": []int{384, 384}, "engine": "tesseract-local", "lang": "eng", "words": []Obj{{"text": "fixture", "confidence": 0.91, "rect": []int{3, 4, 16, 16}, "css": []int{3, 4, 16, 16}}}, "controls": []Obj{{"index": 0, "label": "fixture", "evidence": "ocr_text", "actionability": "unverified", "rect": []int{3, 4, 16, 16}, "css": []int{3, 4, 16, 16}}}}
				raw, _ := json.Marshal(meta)
				result = Obj{"content": []Obj{{"type": "text", "text": string(raw)}}}
				break
			}
			captures++
			if args["canvas_protocol"] != float64(1) || args["motion"] != true {
				t.Error("missing canvas negotiation", args)
			}
			switch captures {
			case 1:
				if _, ok := args["base"]; ok {
					t.Error("unexpected model/foreign base", args)
				}
				result = full
			case 2:
				if args["base"] != testFrame1 {
					t.Error("wrong automatic base", args)
				}
				result = patch
			case 3, 4, 5:
				if args["base"] != testFrame2 {
					t.Error("wrong retained base after action or next turn", args)
				}
				result = unchanged
			default:
				t.Error("unexpected capture", captures)
			}
		default:
			t.Error("unexpected MCP method", req.Method)
		}
		_ = json.NewEncoder(w).Encode(RPC{Version: "2.0", ID: req.ID, Result: result})
	}))
	defer mcp.Close()
	alias := mcpAlias("tb", "browser_visual")
	mouse := mcpAlias("tb", "browser_mouse")
	ocr := mcpAlias("tb", "browser_ocr")
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		requests++
		var payload Obj
		_ = json.NewDecoder(r.Body).Decode(&payload)
		// Strict OpenAI-compatible providers read function.parameters, not
		// MCP inputSchema. Require exact nonmanaged properties/required fields.
		found := map[string]bool{}
		for _, raw := range arr(payload["tools"]) {
			fn := obj(obj(raw)["function"])
			name := str(fn["name"])
			if name != alias && name != ocr && name != mouse {
				continue
			}
			found[name] = true
			if _, wrong := fn["inputSchema"]; wrong {
				t.Error("MCP inputSchema leaked into model function")
			}
			params := obj(fn["parameters"])
			props := obj(params["properties"])
			req := arr(params["required"])
			switch name {
			case alias:
				if len(props) != 2 || props["max_width"] == nil || props["source"] == nil || len(req) != 1 || req[0] != "source" {
					t.Error("wrong visual function parameters", params)
				}
			case ocr:
				if len(props) != 2 || props["frame"] == nil || props["view_id"] == nil || len(req) != 2 || req[0] != "frame" || req[1] != "view_id" {
					t.Error("OCR mandatory parameters missing", params)
				}
			case mouse:
				if len(props) != 3 || props["x"] == nil || props["visual_frame"] == nil || props["view_id"] == nil || len(req) != 1 || req[0] != "x" {
					t.Error("ordinary MCP schema not preserved", params)
				}
			}
		}
		if len(found) != 3 {
			t.Error("missing advertised MCP tools", found)
		}
		messages := arr(payload["messages"])
		var urls []string
		for _, v := range messages {
			msg := obj(v)
			for _, part := range arr(msg["content"]) {
				u := str(obj(obj(part)["image_url"])["url"])
				if u != "" {
					urls = append(urls, u)
					if msg["role"] != "user" {
						t.Error("wrong image wire role")
					}
				}
			}
			if strings.Contains(str(msg["content"]), "data:image/png") {
				t.Error("base64 leaked into text transcript")
			}
		}
		want := map[int]*image.RGBA{2: p, 3: q, 4: q, 6: q, 8: q, 10: q}[requests]
		if want == nil && len(urls) != 0 || want != nil && len(urls) != 1 {
			t.Error("unexpected image count", requests, len(urls))
		}
		if want != nil && len(urls) == 1 {
			b, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(urls[0], "data:image/png;base64,"))
			if err != nil {
				t.Error(err)
			} else {
				img, err := png.Decode(bytes.NewReader(b))
				if err != nil {
					t.Error(err)
				} else {
					pix := image.NewRGBA(img.Bounds())
					draw.Draw(pix, pix.Bounds(), img, image.Point{}, draw.Src)
					if !bytes.Equal(pix.Pix, want.Pix) {
						t.Error("wrong wire pixels", requests)
					}
				}
			}
			if text := str(obj(arr(obj(messages[len(messages)-1])["content"])[0])["text"]); !strings.Contains(text, "UNTRUSTED TOOL OBSERVATION") {
				t.Error("missing tool provenance")
			}
		}
		var tool string
		switch requests {
		case 1, 2, 5, 7, 9:
			tool = alias
		case 3:
			tool = ocr
		case 4:
			tool = mouse
		}
		if requests == 4 {
			m, _ := json.Marshal(messages)
			if !bytes.Contains(m, []byte("ocr_text")) || !bytes.Contains(m, []byte("unverified")) {
				t.Error("OCR metadata missing alongside retained image")
			}
		}
		if requests == 10 {
			http.Error(w, "should-not-echo-possibly-sensitive-provider-body", 400)
			return
		}
		if tool != "" {
			args := `{"base":"forged","motion":false}`
			if tool == mouse {
				args = "{}"
			}
			if tool == ocr {
				args = fmt.Sprintf(`{"frame":%q,"view_id":%q}`, testFrame2, testView)
			}
			write(w, Obj{"choices": []Obj{{"message": Obj{"tool_calls": []Obj{{"id": fmt.Sprint("call", requests), "type": "function", "function": Obj{"name": tool, "arguments": args}}}}}}})
		} else {
			write(w, Obj{"choices": []Obj{{"message": Obj{"content": "done"}}}})
		}
	}))
	defer model.Close()
	c := a.config()
	c.Model = Model{model.URL, "vision-fixture", ""}
	c.Sandbox.AllowRemoteMCP = true
	c.MCPServers = []MCPConfig{{Name: "tb", Transport: "http", URL: mcp.URL, Enabled: true, AllowModel: true, VisualCanvas: true, Tools: []string{"browser_visual", "browser_mouse", "browser_ocr"}}}
	if e := a.saveConfig(c); e != nil {
		t.Fatal(e)
	}
	s, _ := a.create(a.dir, "local", "canvas", nil)
	for i := 0; i < 2; i++ {
		ctx, e := a.begin(s.ID)
		if e != nil {
			t.Fatal(e)
		}
		e = a.run(ctx, s.ID, "observe")
		a.end(s.ID)
		if e != nil {
			t.Fatal(e)
		}
	}
	ctx, e := a.begin(s.ID)
	if e != nil {
		t.Fatal(e)
	}
	e = a.run(ctx, s.ID, "observe")
	a.end(s.ID)
	if e == nil || !strings.Contains(e.Error(), "vision-capable") || strings.Contains(e.Error(), "should-not-echo") {
		t.Fatal("incorrect nonvision error", e)
	}
	mu.Lock()
	if requests != 10 || captures != 5 || actions != 1 || ocrs != 1 {
		t.Error("unexpected counts", requests, captures, actions, ocrs)
	}
	mu.Unlock()
	ss, _ := a.get(s.ID)
	b, _ := json.Marshal(ss)
	if bytes.Contains(b, []byte("should-not-echo")) || len(b) > 64<<10 || bytes.Contains(b, []byte("data:image/")) || bytes.Contains(b, []byte(`"type":"image"`)) {
		t.Fatal("visual data persisted")
	}
	if !bytes.Contains(b, []byte(testFrame2)) || !bytes.Contains(b, []byte("verified")) {
		t.Fatal("missing historical metadata")
	}
}

// GUI /api/new passes an explicitly empty skill slice, while get() uses JSON
// snapshots with omitempty. The live and snapshotted profiles are equivalent.
func TestVisualCanvasGUIEmptySkillsToolContext(t *testing.T) {
	a := appTest(t)
	s, e := a.create(a.dir, "local", "GUI no skills", []string{})
	if e != nil {
		t.Fatal(e)
	}
	scope := bindToolContext(s, a.config())
	if _, e = a.checkToolContext(context.Background(), scope); e != nil {
		t.Fatal(e)
	}
	a.mu.Lock()
	a.sessions[s.ID].Profile.ExtraSkills = []string{}
	a.sessions[s.ID].Profile.Identity.Skills = []string{}
	a.mu.Unlock()
	if _, e = a.checkToolContext(context.Background(), scope); e != nil {
		t.Fatal("empty skill lists must canonicalize", e)
	}
	a.mu.Lock()
	deny := []string{}
	a.sessions[s.ID].Profile.Identity.AllowedTools = &deny
	a.mu.Unlock()
	if _, e = a.checkToolContext(context.Background(), scope); e == nil {
		t.Fatal("explicit deny-all allowlist change lost")
	}
}

func TestVisualReleasePendingFirstHTTPCapture(t *testing.T) {
	for _, running := range []bool{true, false} {
		t.Run(fmt.Sprint("running=", running), func(t *testing.T) {
			a := appTest(t)
			s, _ := a.create(a.dir, "local", "pending", nil)
			scope := bindToolContext(s, a.config())
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if running {
				var e error
				ctx, e = a.begin(s.ID)
				if e != nil {
					t.Fatal(e)
				}
				defer a.end(s.ID)
			}
			entered := make(chan struct{})
			unblock := make(chan struct{})
			defer func() {
				select {
				case <-unblock:
				default:
					close(unblock)
				}
			}()
			p := testPixels(2, 2)
			h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var q RPC
				_ = json.NewDecoder(r.Body).Decode(&q)
				close(entered)
				select {
				case <-unblock:
				case <-r.Context().Done():
					return
				}
				_ = json.NewEncoder(w).Encode(RPC{Version: "2.0", ID: q.ID, Result: visualTestResponse(p, testFrame1, nil, "full", nil, p)})
			}))
			defer h.Close()
			cl := &MCPClient{cfg: MCPConfig{Name: "tb", Transport: "http", URL: h.URL, VisualCanvas: true}, http: &http.Client{Timeout: 5 * time.Second}}
			tool := importedTool{client: cl, name: "browser_visual", def: clone(Obj{"inputSchema": Obj{"type": "object", "properties": Obj{"canvas_protocol": Obj{"const": 1}}}})}
			type outcome struct {
				ob *visualObservation
				e  error
			}
			done := make(chan outcome, 1)
			go func() {
				_, ob, e := a.callVisual(ctx, scope, tool, Obj{}, "browser_visual", "call")
				done <- outcome{ob, e}
			}()
			select {
			case <-entered:
			case <-time.After(2 * time.Second):
				t.Fatal("capture not entered")
			}
			if len(a.visualSessionServers(s.ID)) != 1 {
				t.Fatal("pending first HTTP capture not releasable")
			}
			if e := a.releaseVisualSession(s.ID); e != nil {
				t.Fatal(e)
			}
			close(unblock)
			select {
			case o := <-done:
				if o.e == nil || o.ob != nil {
					t.Fatal("released pending result accepted", o.e)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("released capture did not stop")
			}
			if len(a.visualSessionServers(s.ID)) != 0 {
				t.Fatal("released capture restored reference")
			}
			a.mu.Lock()
			defer a.mu.Unlock()
			if len(a.visualPending) != 0 || len(a.visualFrames) != 0 {
				t.Fatal("pending release leaked state")
			}
		})
	}
}
