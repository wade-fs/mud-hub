package signaling

import (
	"os/exec"
	"testing"
)

// 回歸測試：實際執行網頁的文字顯示函式，顯示文字中的 [標籤|指令] 不得跳出屬性或變成指令碼
func TestWebCommandLinksCannotInjectScript(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available")
	}
	const script = `
const html = require("fs").readFileSync(process.argv[1], "utf8");
const grab = n => html.match(new RegExp("\\nfunction " + n + "\\([\\s\\S]*?\\n}\\n"))[0];
let out = "";
global.document = { getElementById: () => ({ appendChild: d => out = d.innerHTML }), createElement: () => ({}) };
global.flushScreenIfNeeded = () => {}; global.screenMode = true;
eval(grab("parseOutput") + grab("appendLook") + "global.appendLook = appendLook;");
const attacks = ['[a|" onmouseover="alert(1)]', "[a|\\');alert(2);//]", '[a" onclick="x|b]',
  '[a|$HIR$" autofocus onfocus="x$NOR$]', '<img src=x onerror=alert(1)>', '[<img src=x onerror=1>|y]', '[a|&quot; x=&quot;]'];
const allowedTag = /^<(\/span|span style="[^"<>]*"|span class="cmd-link" data-cmd="[^"<>]*" onclick="sendCmd\(this\.dataset\.cmd\)"|hr style='[^'<>]*')>$/;
for (const a of attacks) {
  appendLook(a);
  for (const tag of out.match(/<[^>]*>?/g) || [])
    if (!allowedTag.test(tag)) { console.log(JSON.stringify(a) + " produced " + tag); process.exitCode = 1; }
}
appendLook("[北方|go north]");
if (!out.includes('data-cmd="go north"') || !out.includes(">北方</span>")) { console.log("normal link broken: " + out); process.exitCode = 1; }
`
	if out, err := exec.Command(node, "-e", script, "../../../web/index.html").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
