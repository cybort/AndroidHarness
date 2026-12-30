//go:build linux || darwin

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestVisualPeerNaturalExitReapsRedirectedDescendant(t *testing.T) {
	python, e := exec.LookPath("python3")
	if e != nil {
		t.Skip("Python 3 fixture unavailable")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "parent.py")
	pidPath := filepath.Join(dir, "child.pid")
	// Simulate the actual OCR pattern: the subprocess redirects output away
	// from the MCP wire. Parent exits naturally without waiting for it.
	source := `import subprocess,sys
p=subprocess.Popen([sys.executable,"-c","import time; time.sleep(30)",sys.argv[1]],stdin=subprocess.DEVNULL,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
with open(sys.argv[1],"w") as f: f.write(str(p.pid))
`
	if e = os.WriteFile(script, []byte(source), 0600); e != nil {
		t.Fatal(e)
	}
	p, e := startPeerMode(Agent{Name: "visual-natural-exit", Command: python, Args: []string{script, pidPath}}, dir, func(Obj) {}, func(Obj) Obj { return nil }, true)
	if e != nil {
		t.Fatal(e)
	}
	defer p.close()
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
		t.Fatal("parent did not exit")
	}
	b, e := os.ReadFile(pidPath)
	if e != nil {
		t.Fatal(e)
	}
	pid, e := strconv.Atoi(string(b))
	if e != nil || pid <= 1 {
		t.Fatal("invalid fixture child PID", e)
	}
	// A killed child may remain a zombie until adopted/reaped by the host.
	// It is not executing and holds no browser/socket/file resources.
	running := func() bool {
		if runtime.GOOS == "linux" {
			raw, e := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
			if os.IsNotExist(e) {
				return false
			}
			if e != nil {
				return true
			}
			j := strings.LastIndexByte(string(raw), ')')
			return j < 0 || len(raw) <= j+2 || raw[j+2] != 'Z'
		}
		raw, e := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
		if e != nil || strings.TrimSpace(string(raw)) == "" {
			return false
		}
		return !strings.HasPrefix(strings.TrimSpace(string(raw)), "Z")
	}
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); {
		if !running() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Avoid a lingering fixture on regression; only terminate the process
	// whose command line includes our unique test path.
	cmd, e := exec.Command("ps", "-o", "command=", "-p", strconv.Itoa(pid)).Output()
	if e == nil && strings.Contains(string(cmd), pidPath) {
		if child, e := os.FindProcess(pid); e == nil {
			_ = child.Kill()
		}
	}
	t.Fatal("redirected child survived natural visual MCP parent exit")
}

func TestVisualPeerBlockedWriteTimeout(t *testing.T) {
	python, e := exec.LookPath("python3")
	if e != nil {
		t.Skip("Python unavailable")
	}
	p, e := startPeerMode(Agent{Name: "visual-blocked", Command: python, Args: []string{"-c", "import time;time.sleep(30)"}}, t.TempDir(), func(Obj) {}, func(Obj) Obj { return nil }, true)
	if e != nil {
		t.Fatal(e)
	}
	defer p.close()
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	started := time.Now()
	e = p.sendRequest(ctx, RPC{Version: "2.0", Method: "tools/call", Params: Obj{"large": strings.Repeat("x", 1<<20)}})
	if !errors.Is(e, context.DeadlineExceeded) || time.Since(started) > 2*time.Second {
		t.Fatal("blocked visual pipe write was not bounded", e)
	}
	select {
	case <-p.done:
	case <-time.After(2 * time.Second):
		t.Fatal("blocked writer process survived timeout")
	}
}
