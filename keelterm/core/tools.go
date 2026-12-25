package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
)

var nameRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
var placeholder = regexp.MustCompile(`\{\{([A-Za-z0-9_-]+)\}\}`)

func validateConfig(c Config) error {
	if e := validateReviewRules(c); e != nil {
		return e
	}
	if e := validateProfiles(c); e != nil {
		return e
	}
	if e := validateMCP(c); e != nil {
		return e
	}
	seen := map[string]bool{"platform_info": true, "workspace_read": true, "workspace_create": true, "sandbox_https_get": true, programTool: true, collabToolName: true}
	for _, t := range c.Tools {
		if !nameRE.MatchString(t.Name) || seen[t.Name] || str(t.Schema["type"]) != "object" {
			return fmt.Errorf("invalid or duplicate tool %q", t.Name)
		}
		seen[t.Name] = true
		if e := validateToolBackend(t); e != nil {
			return fmt.Errorf("tool %s: %w", t.Name, e)
		}
	}
	seen = map[string]bool{"local": true}
	for _, a := range c.Agents {
		if !nameRE.MatchString(a.Name) || seen[a.Name] || a.Command == "" {
			return fmt.Errorf("invalid agent %q", a.Name)
		}
		seen[a.Name] = true
	}
	return nil
}
func checkArgs(schema Obj, args Obj) error {
	props := obj(schema["properties"])
	for _, v := range arr(schema["required"]) {
		if _, ok := args[str(v)]; !ok {
			return fmt.Errorf("missing argument %s", str(v))
		}
	}
	for k, v := range args {
		p, ok := props[k]
		if !ok {
			return fmt.Errorf("unknown argument %s", k)
		}
		typ := str(obj(p)["type"])
		valid := false
		switch typ {
		case "string":
			_, valid = v.(string)
		case "boolean":
			_, valid = v.(bool)
		case "number":
			_, valid = v.(float64)
		case "integer":
			n, ok := v.(float64)
			valid = ok && n == float64(int64(n))
		default:
			return fmt.Errorf("unsupported argument type %s", typ)
		}
		if !valid {
			return fmt.Errorf("invalid argument %s (%s)", k, typ)
		}
		if en := arr(obj(p)["enum"]); len(en) > 0 {
			match := false
			for _, x := range en {
				if fmt.Sprint(x) == fmt.Sprint(v) {
					match = true
				}
			}
			if !match {
				return fmt.Errorf("invalid enum %s", k)
			}
		}
	}
	return nil
}

type capped struct {
	b         bytes.Buffer
	n         int
	truncated bool
}

func (w *capped) Write(p []byte) (int, error) {
	n := len(p)
	left := w.n - w.b.Len()
	if left > 0 {
		if left > n {
			left = n
		}
		w.b.Write(p[:left])
	}
	if left < n {
		w.truncated = true
	}
	return n, nil
}
func (w *capped) String() string {
	if w.truncated {
		return w.b.String() + "\n[output truncated]"
	}
	return w.b.String()
}
func cleanEnv() []string {
	var out []string
	for _, k := range []string{"PATH", "HOME", "USERPROFILE", "SYSTEMROOT", "SystemRoot", "WINDIR", "TEMP", "TMP", "TMPDIR", "LANG", "LC_ALL", "TERM", "PREFIX", "ANDROID_ROOT", "ANDROID_DATA", "PATHEXT", "APPDATA", "LOCALAPPDATA", "COMSPEC"} {
		if v, ok := os.LookupEnv(k); ok {
			out = append(out, k+"="+v)
		}
	}
	return out
}
func execTool(ctx context.Context, c Config, name string, args Obj, cwd, channel string) (string, error) {
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if name == "platform_info" {
		if len(args) != 0 {
			return "", errors.New("unexpected arguments")
		}
		return runtime.GOOS + "/" + runtime.GOARCH, nil
	}
	var t *Tool
	for _, x := range c.Tools {
		if x.Name == name {
			y := x
			t = &y
			break
		}
	}
	if t == nil || !t.Enabled || (channel == "mcp" && !t.Expose) || (channel == "model" && !t.AllowModel) {
		return "", errors.New("tool not enabled for this channel")
	}
	if e := checkArgs(t.Schema, args); e != nil {
		return "", e
	}
	var argv []string
	for _, x := range t.Args {
		missing := false
		y := placeholder.ReplaceAllStringFunc(x, func(p string) string {
			k := placeholder.FindStringSubmatch(p)[1]
			v, ok := args[k]
			if !ok {
				missing = true
			}
			return fmt.Sprint(v)
		})
		if missing {
			return "", errors.New("missing template argument")
		}
		argv = append(argv, y)
	}
	if e := policyAllow(c, *t, channel); e != nil {
		return "", e
	}
	return executeRegistered(ctx, *t, argv, args, cwd)
}
func toolDefs(c Config, channel string) []Obj {
	out := []Obj{{"name": "platform_info", "description": "Get operating system and CPU architecture", "inputSchema": Obj{"type": "object", "properties": Obj{}, "additionalProperties": false}}}
	for _, t := range c.Tools {
		if channel == "mcp" && t.WASM != nil && len(t.WASM.InputPaths) > 0 {
			continue
		}
		if t.Enabled && ((channel == "mcp" && t.Expose) || (channel == "model" && t.AllowModel) || channel == "gui") {
			if (t.backend() == "wazero" && !wasmAvailable() || t.backend() == "native" && !c.Sandbox.TrustedNative || t.backend() == "linux-bwrap" && !linuxSandboxAvailable()) && channel != "gui" {
				continue
			}
			d := Obj{"name": t.Name, "description": t.Description, "inputSchema": t.Schema}
			if channel == "gui" {
				d["backend"] = t.backend()
				d["available"] = (t.backend() != "wazero" || wasmAvailable()) && (t.backend() != "native" || c.Sandbox.TrustedNative) && (t.backend() != "linux-bwrap" || linuxSandboxAvailable())
			}
			out = append(out, d)
		}
	}
	return out
}

type Skill struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Path        string `json:"path"`
	Body        string `json:"-"`
}

var skillRE = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

func skills(c Config) []Skill {
	out := []Skill{}
	seen := map[string]bool{}
	for _, root := range c.SkillDirs {
		entries, _ := os.ReadDir(root)
		for _, d := range entries {
			if !d.IsDir() || !skillRE.MatchString(d.Name()) || len(d.Name()) > 64 || seen[d.Name()] {
				continue
			}
			p := filepath.Join(root, d.Name(), "SKILL.md")
			f, e := os.Open(p)
			if e != nil {
				continue
			}
			b, e := io.ReadAll(io.LimitReader(f, 128*1024+1))
			f.Close()
			if e != nil || len(b) > 128*1024 {
				continue
			}
			parts := strings.SplitN(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n---\n", 2)
			if len(parts) != 2 || !strings.HasPrefix(parts[0], "---\n") {
				continue
			}
			name, desc := "", ""
			inDesc := false
			for _, l := range strings.Split(parts[0], "\n") {
				if strings.HasPrefix(l, "name:") {
					name = strings.Trim(strings.TrimSpace(strings.TrimPrefix(l, "name:")), `"'`)
					inDesc = false
				} else if strings.HasPrefix(l, "description:") {
					desc = strings.Trim(strings.TrimSpace(strings.TrimPrefix(l, "description:")), `"'`)
					inDesc = desc == "|" || desc == ">"
					if inDesc {
						desc = ""
					}
				} else if inDesc && (strings.HasPrefix(l, " ") || strings.HasPrefix(l, "\t")) {
					desc += " " + strings.TrimSpace(l)
				} else {
					inDesc = false
				}
			}
			desc = strings.TrimSpace(desc)
			if name != d.Name() || desc == "" || len(desc) > 1024 {
				continue
			}
			seen[name] = true
			out = append(out, Skill{name, desc, p, parts[1]})
		}
	}
	return out
}
func skillText(c Config, selected []string) string {
	var b strings.Builder
	for _, s := range skills(c) {
		for _, n := range selected {
			if n == s.Name {
				fmt.Fprintf(&b, "\n\n[User-selected skill %s]\n%s", s.Name, s.Body)
			}
		}
	}
	return b.String()
}
func parseArgs(s string) (Obj, error) {
	var a Obj
	if e := json.Unmarshal([]byte(s), &a); e != nil {
		return nil, e
	}
	if a == nil {
		a = Obj{}
	}
	return a, nil
}

// A turn sees the schema advertised at its beginning, but permissions are
// checked again before each local tool execution. Replacing a tool mid-turn
// cannot silently switch its backend, module, schema or command.
func execTurnTool(ctx context.Context, snapshot, current Config, name string, args Obj, cwd string) (string, error) {
	if name == "platform_info" {
		return execTool(ctx, current, name, args, cwd, "model")
	}
	var old, now *Tool
	for _, v := range snapshot.Tools {
		if v.Name == name {
			v := v
			old = &v
			break
		}
	}
	for _, v := range current.Tools {
		if v.Name == name {
			v := v
			now = &v
			break
		}
	}
	if old == nil || now == nil || !old.Enabled || !old.AllowModel {
		return "", errors.New("tool not advertised in this turn")
	}
	if !now.Enabled || !now.AllowModel {
		return "", errors.New("tool permission revoked")
	}
	x, y := *old, *now
	x.Enabled = false
	x.AllowModel = false
	x.Expose = false
	y.Enabled = false
	y.AllowModel = false
	y.Expose = false
	if !reflect.DeepEqual(x, y) {
		return "", errors.New("tool definition changed; start a new turn")
	}
	return execTool(ctx, current, name, args, cwd, "model")
}
