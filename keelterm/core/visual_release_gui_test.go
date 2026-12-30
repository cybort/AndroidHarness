package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// Exercise the actual browser handler and pure visibility helper without
// opening a browser. Node is already used for GUI syntax in CI.
func TestVisualReleaseGUISelectedSession(t *testing.T) {
	node, e := exec.LookPath("node")
	if e != nil {
		t.Skip("Node unavailable")
	}
	raw, e := os.ReadFile("web/app.js")
	if e != nil {
		t.Fatal(e)
	}
	code := string(raw)
	part := func(start, end string) string {
		i := strings.Index(code, start)
		if i < 0 {
			t.Fatalf("missing handler start: %s", start)
		}
		j := strings.Index(code[i:], end)
		if j < 0 {
			t.Fatalf("missing handler end: %s", end)
		}
		return code[i : i+j]
	}
	helper := part("function visualReleaseTarget(", "function render(){")
	handler := part("$('releaseVisual').onclick=", "$('cancel').onclick=")
	script := `let session={id:'A',visualServers:['tb']},current='A';
const button={};const $=()=>button;const sent=[];
async function api(path,p){sent.push(p.id)} async function refresh(){}function toast(){}
` + helper + handler + `
(async()=>{
 syncVisualRelease();if(button.hidden||button.disabled)throw Error("owner button hidden");
 await button.onclick();current='B';syncVisualRelease();
 if(!button.hidden||!button.disabled)throw Error("stale control visible");
 await button.onclick();session={id:'B',visualServers:['tb']};syncVisualRelease();
 if(button.hidden||button.disabled)throw Error("new owner button hidden");
 await button.onclick();current=null;syncVisualRelease();await button.onclick();
 if(JSON.stringify(sent)!=='["A","B"]')throw Error("wrong session release "+JSON.stringify(sent));
})().catch(e=>{console.error(e);process.exitCode=1});
`
	if b, e := exec.Command(node, "-e", script).CombinedOutput(); e != nil {
		t.Fatalf("actual GUI handler: %v %s", e, b)
	}
}
