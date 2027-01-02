package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Run the complete embedded JS against the same in-memory Go handler a
// browser uses. Only the DOM and fetch transport are replaced. The child
// is given no service address, and no server is started by this test.
func runPanelPage(t *testing.T, p *localPanel, checks string) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is needed to execute the embedded panel")
	}
	asset, err := panelAssets.ReadFile("panel/panel.js")
	if err != nil {
		t.Fatal(err)
	}
	html, err := panelAssets.ReadFile("panel/index.html")
	if err != nil {
		t.Fatal(err)
	}
	var script bytes.Buffer
	script.WriteString(`"use strict";
const assert=require("node:assert/strict"), crypto=require("node:crypto");
const replies=require("node:readline").createInterface({input:process.stdin,crlfDelay:Infinity});
const input=replies[Symbol.asyncIterator](), trace=[];
async function fetch(path,req){
  process.stdout.write(JSON.stringify({path,...req})+"\n");
  const {code,data,headers}=JSON.parse((await input.next()).value);
  const response=new Map(Object.entries(headers).map(([k,v])=>[k.toLowerCase(),v.join(", ")]));
  const body=req.body&&JSON.parse(req.body);
  trace.push({path,body,data,code,want:req.want||200,headers:req.headers});
  return {ok:code>=200&&code<300,json:async()=>data,headers:{get:key=>response.get(key.toLowerCase())??null}};
}
` + panelCommDOM)
	// Initialize the hidden and disabled states of actual markup, including
	// the empty downloads pane, rather than making every HTML button active.
	script.WriteString("const markup=")
	if err := json.NewEncoder(&script).Encode(string(html)); err != nil {
		t.Fatal(err)
	}
	script.WriteString(`;
for(const [tag,id] of markup.matchAll(/<[^>]*\bid="([^"]+)"[^>]*>/g)){
  const e=document.getElementById(id);
  e.hidden=/\bhidden\b/.test(tag);e.disabled=/\bdisabled\b/.test(tag);
}
document.getElementById=id=>{assert.ok(Object.hasOwn(ids,id),"missing element "+id);return ids[id]};
`)
	script.Write(asset)
	script.WriteString(`
(async()=>{
  const click=async el=>{assert(el&&!el.hidden&&!el.disabled&&!busy,el?.textContent||"disabled");await el.onclick()};
  const find=label=>content.querySelectorAll("button").find(b=>b.textContent===label);
  const choose=(el,value)=>{assert(el.options.some(o=>o.value===value));el.value=value;el.onchange()};
  const calls=op=>trace.filter(r=>r.body?.op===op);
  while(busy)await new Promise(resolve=>setImmediate(resolve));
  assert.equal(selected.comm,"ws02",$("notice").textContent);
` + checks + `
  assert(trace.every(r=>r.code===r.want),"unexpected failed request");
})().catch(e=>{console.error(e);process.exitCode=1}).finally(()=>{
  process.stdout.write('{"end":true}\n');replies.close()
});
`)
	file := filepath.Join(t.TempDir(), "panel.cjs")
	if err := os.WriteFile(file, script.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, file)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = in.Close()
		if err := cmd.Wait(); err != nil {
			t.Errorf("panel: %v\n%s", err, stderr.String())
		}
	}()
	scanner := bufio.NewScanner(out)
	writer := json.NewEncoder(in)
	for scanner.Scan() {
		var q struct {
			Path, Method, Body string
			Headers            map[string]string
			Want               int
			End                bool
		}
		if err := json.Unmarshal(scanner.Bytes(), &q); err != nil {
			t.Fatal(err)
		}
		if q.End {
			return
		}
		r := panelFixtureRequest(t, q.Method, q.Path, q.Body)
		r.Header.Del("X-Local-Panel")
		r.Header.Del("Content-Type")
		for name, value := range q.Headers {
			r.Header.Set(name, value)
		}
		if q.Want == 0 {
			q.Want = 200
		}
		if q.Want != 200 && q.Want != 202 && q.Want != 409 {
			t.Fatalf("unsupported expected response %d", q.Want)
		}
		w := panelRecord(t, p, r, q.Want)
		if err := writer.Encode(row{"code": w.Code, "data": json.RawMessage(w.Body.Bytes()), "headers": w.Header()}); err != nil {
			t.Fatal(err)
		}
	}
	t.Fatalf("incomplete panel exchange: %v", scanner.Err())
}
