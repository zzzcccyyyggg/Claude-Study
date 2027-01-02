package main

import (
	"bytes"
	"net/http"
	"path/filepath"
	"testing"

	"wscompute/wxbridge"
)

func TestPanelTargetAllocationSameIDPage(t *testing.T) {
	f := newPanelComputeFixture(t, false)
	f.call("POST", "", `{"name":"乙区","cpus":1,"memoryMB":2048}`, 202)
	runPanelPage(t, f.p, `
  // A second tab can replace a workspace completely between two list reads.
  const collection="/api/workspaces";
  // Free the single running communication slot without changing its ID.
  await request(collection+"/ws02/stop",{});await refresh();
  const replaceWork=async()=>{
    await request(collection+"/ws03/destroy",{name:"乙区",deleteHome:true});
    const reply=await fetch(collection,{method:"POST",want:202,
      headers:{"X-Local-Panel":"1","Content-Type":"application/json"},
      body:JSON.stringify({name:"乙区",cpus:1,memoryMB:2048})});
    assert.equal((await reply.json()).id,"ws03");
  };
  create("comm");
  const fieldFor=label=>all(content).find(e=>e.tagName==="LABEL"&&e.children[0]===label).children[1];
  const target=fieldFor("连接到工作区"),name=fieldFor("显示名"),memory=fieldFor("内存 (MiB)");
  const submit=find("确认创建");
  name.value="新通讯"; memory.value="2051";
  choose(target,"ws03");
  assert(!submit.disabled);
  await replaceWork();
  await watchBadges();
  assert.equal(target.value,"","replacement hidden between two list reads left a stale choice");
  assert(submit.disabled);assert.match(content.textContent,/ws03.*重新选择/);
  assert.equal(name.value,"新通讯");assert.equal(memory.value,"2051");
  await watchBadges();assert.equal(target.value,"");assert(submit.disabled);
  choose(target,"ws03");
  const exchange=fetch;
  const send=async(want,failRead=false)=>{
    const before=trace.length;
    fetch=async(path,req)=>{
      if(path===collection&&req.method==="POST")req.want=want;
      if(path===collection&&req.method==="GET"&&failRead)throw new TypeError("temporary read failure");
      return exchange(path,req);
    };
    try{
      content.querySelector("form").onsubmit({preventDefault(){}});
      while(busy)await new Promise(resolve=>setImmediate(resolve));
    }finally{fetch=exchange}
    const sent=trace.slice(before).filter(r=>r.path===collection&&r.body);
    assert.equal(sent.length,1,content.querySelector(".resource-host")?.textContent);
    assert.equal(sent[0].body.target,"ws03");
    assert.equal(sent[0].body.memoryMB,2051);
    assert(!Object.hasOwn(sent[0].body,"targetAllocation"));
    const label=sent[0].headers["X-Local-Target-Allocation"];
    assert(label&&!JSON.stringify(sent[0].body).includes(label));
    return label;
  };
  // Race a POST without any intervening GET. A stale write must not
  // create anything, retry automatically or discard the other fields.
  await replaceWork();
  const stale=await send(409);
  assert(dialog.open&&submit.disabled);assert.equal(target.value,"");
  assert.match(content.textContent,/ws03.*重新选择/);
  assert.equal(name.value,"新通讯");assert.equal(memory.value,"2051");
  choose(target,"ws03");
  // Deliver an older poll only after a 409 whose follow-up read failed.
  let release,ready;
  const arrived=new Promise(done=>ready=done);
  fetch=async(path,req)=>{
    const reply=await exchange(path,req);
    await new Promise(done=>{release=done;ready()});
    return reply;
  };
  const late=watchBadges();
  await arrived;fetch=exchange;
  await replaceWork();
  const stale2=await send(409,true);
  assert.notEqual(stale,stale2);
  release();await late;
  assert(submit.disabled&&!target.options.some(o=>o.value==="ws03"));
  await watchBadges();
  assert(submit.disabled);assert.equal(target.value,"");
  choose(target,"ws03");
  const current=await send(202);
  assert.notEqual(current,stale2);assert(!dialog.open);
  assert.equal(get("ws04").target,"ws03");
`)
	m := f.p.z.manager
	if m.Authorize("ws04", "ws03") != nil || m.Authorize("ws04", "ws01") == nil || m.AuthorizeFiles("ws04", "ws03") == nil || len(m.List()) != 4 {
		t.Fatal("unexpected number of areas or grants after explicit reselection")
	}
}

func TestPanelTargetAllocationSinglePage(t *testing.T) {
	f := newPanelComputeFixture(t, false)
	runPanelPage(t, f.p, `
  const work=get("ws01");
  create("comm");
  const target=all(content).find(e=>e.tagName==="LABEL"&&e.children[0]==="连接到工作区").children[1];
  assert.equal(target.value,"ws01");
  await request("/api/workspaces/ws01/stop",{});
  await watchBadges();assert.equal(target.value,"ws01");
  await request("/api/workspaces/ws01/start",{});
  await watchBadges();assert.equal(target.value,"ws01");
  await request("/api/workspaces/ws01/destroy",{name:work.name,deleteHome:true});
  await fetch("/api/workspaces",{method:"POST",want:202,headers:{"X-Local-Panel":"1","Content-Type":"application/json"},
    body:JSON.stringify({name:work.name})});
  await refresh();
  assert.equal(target.value,"");
  assert.equal(target.options.length,2);assert(find("确认创建").disabled);
  await refresh();assert.equal(target.value,"");
  choose(target,"ws01");assert(!find("确认创建").disabled);
`)
}

func TestPanelTargetAllocationReopenedDraft(t *testing.T) {
	f := newPanelComputeFixture(t, false)
	runPanelPage(t, f.p, `
  const path="/api/workspaces",work=get("ws01");
  await request(path+"/ws02/stop",{});await refresh();
  const shown=items,original=get("ws01").targetAllocation;
  const fieldFor=label=>all(content).find(e=>e.tagName==="LABEL"&&e.children[0]===label).children[1];
  const target=()=>fieldFor("连接到工作区");
  create("comm");
  assert.equal(target().value,"ws01");
  await request(path+"/ws01/destroy",{name:work.name,deleteHome:true});
  await watchBadges();
  assert.equal(target().value,"");assert(find("确认创建").disabled);
  dialog.close();
  create("comm");
  assert.equal(target().value,"","reopened draft still offered a removed workspace");
  assert(target().disabled&&find("确认创建").disabled);
  dialog.close();
  await fetch(path,{method:"POST",want:202,headers:{"X-Local-Panel":"1","Content-Type":"application/json"},
    body:JSON.stringify({name:work.name})});
  await watchBadges();
  assert.equal(items,shown);
  assert.equal(get("ws01").targetAllocation,original,"poll rewrote the full inventory");
  create("comm");
  assert.equal(target().value,"ws01");assert(!find("确认创建").disabled);
  fieldFor("显示名").value="新通讯";
  const exchange=fetch;
  fetch=(url,req)=>exchange(url,url===path&&req.method==="POST"?{...req,want:202}:req);
  content.querySelector("form").onsubmit({preventDefault(){}});
  while(busy)await new Promise(resolve=>setImmediate(resolve));
  const posts=trace.filter(r=>r.path===path&&r.body?.role==="comm");
  assert.equal(posts.length,1);
  assert.notEqual(posts[0].headers["X-Local-Target-Allocation"],original);
  assert.equal(posts[0].body.target,"ws01");
  assert(!dialog.open);
`)
}

func panelWorkHeaders(t *testing.T, p *localPanel) http.Header {
	t.Helper()
	reply := panelRecord(t, p, panelFixtureRequest(t, "GET", panelCollectionPath, ""), 200)
	h := reply.Header()
	for _, id := range []string{"ws01", "ws02", "ws03"} {
		tag := h.Get(panelTargetHeader + "-" + id)
		if tag != "" && bytes.Contains(reply.Body.Bytes(), []byte(tag)) {
			t.Fatal("work label leaked into collection JSON")
		}
	}
	return h
}

func postPanelWork(t *testing.T, p *localPanel, body string, want int, code string, tags ...string) {
	t.Helper()
	req := panelFixtureRequest(t, "POST", panelCollectionPath, body)
	for _, tag := range tags {
		req.Header.Add(panelTargetHeader, tag)
	}
	panelJSON(t, p, req, want, code, nil)
}

func panelTargetHistory(t *testing.T, p *localPanel) []byte {
	t.Helper()
	snap, err := p.z.history.checkpoint()
	if err != nil {
		t.Fatal(err)
	}
	return snap["snapshot"].([]byte)
}

func TestPanelTargetAllocationHTTP(t *testing.T) {
	f := newPanelComputeFixture(t, true)
	f.p.z.history = &zoneHistory{Version: 1, QueueClock: true, Epoch: f.p.z.now, Empty: true}
	const work = `{"name":"乙区","cpus":1,"memoryMB":2048}`
	const comm = `{"name":"新通讯","role":"comm","target":"ws02","orcalink":false}`
	const a = panelTargetHeader + "-ws01"
	const b = panelTargetHeader + "-ws02"
	f.call("POST", "", `{"name":"甲区"}`, 202)
	f.call("POST", "", work, 202)
	first := panelWorkHeaders(t, f.p)
	left, right := first.Get(a), first.Get(b)
	if left == "" || right == "" || left == right {
		t.Fatal("independent work labels required")
	}
	f.call("POST", "/ws02/stop", `{}`, 200)
	if panelWorkHeaders(t, f.p).Get(b) != right {
		t.Fatal("stop changed target")
	}
	f.call("POST", "/ws02/start", `{}`, 200)
	if panelWorkHeaders(t, f.p).Get(b) != right {
		t.Fatal("start changed target")
	}
	f.call("POST", "/ws02/destroy", `{"name":"乙区","deleteHome":true}`, 200)
	f.call("POST", "", work, 202)
	// No GET in between. The old label is still in the panel's cache.
	before := panelTargetHistory(t, f.p)
	postPanelWork(t, f.p, comm, 409, "STALE_TARGET", right)
	if !bytes.Equal(before, panelTargetHistory(t, f.p)) || len(f.p.z.manager.List()) != 2 {
		t.Fatal("stale POST was journalled or allocated")
	}
	second := panelWorkHeaders(t, f.p)
	fresh := second.Get(b)
	if second.Get(a) != left || fresh == "" || fresh == right {
		t.Fatal("wrong replacement labels")
	}
	for _, tags := range [][]string{{left}, {right}, {""}, {fresh, fresh}, {fresh + "," + right}} {
		postPanelWork(t, f.p, comm, 409, "STALE_TARGET", tags...)
	}
	postPanelWork(t, f.p, work, 400, "BAD_REQUEST", fresh)
	postPanelWork(t, f.p, `{"name":"通讯","role":"comm","target":false}`, 400, "BAD_REQUEST", fresh)
	badPath := panelFixtureRequest(t, "POST", panelCollectionPath+"/ws02/stop", `{}`)
	badPath.Header.Set(panelTargetHeader, fresh)
	panelJSON(t, f.p, badPath, 400, "BAD_REQUEST", nil)
	if !bytes.Equal(before, panelTargetHistory(t, f.p)) {
		t.Fatal("invalid or read-only requests modified history")
	}
	postPanelWork(t, f.p, comm, 202, "", fresh)
	m := f.p.z.manager
	c, ok := m.Get("ws03")
	if !ok || c.Target != "ws02" || c.Link.Enabled || c.Xfer.Enabled {
		t.Fatal("wrong target or unintended pairing")
	}
	if panelWorkHeaders(t, f.p).Get(panelTargetHeader+"-ws03") != "" {
		t.Fatal("offered a communication area as a work target")
	}
	f.call("POST", "/ws02/destroy", `{"name":"乙区","deleteHome":false}`, 200)
	if panelWorkHeaders(t, f.p).Get(b) != "" {
		t.Fatal("retained work area still offered")
	}
	postPanelWork(t, f.p, comm, 409, "STALE_TARGET", fresh)
}

func TestPanelTargetAllocationReopen(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "session")
	open := func() (*localPanel, func()) {
		t.Helper()
		s, err := wxbridge.OpenStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		z, err := loadStoredHost(t.Context(), s, s.Created(), true)
		if err != nil {
			s.Close()
			t.Fatal(err)
		}
		z.store = s
		p := &localPanel{z: z, host: panelFixtureHost}
		return p, func() { p.stopComputeCache(); z.close(); s.Close() }
	}
	const work = `{"name":"甲区"}`
	const draft = `{"name":"通讯区","role":"comm","target":"ws01","orcalink":false}`
	const key = panelTargetHeader + "-ws01"
	var first string
	func() {
		p, done := open()
		defer done()
		postPanelWork(t, p, work, 202, "")
		first = panelWorkHeaders(t, p).Get(key)
		if first == "" {
			t.Fatal("missing original work label")
		}
		postPanelWork(t, p, draft, 202, "", first)
		if bytes.Contains(panelTargetHistory(t, p), []byte(first)) {
			t.Fatal("HTTP precondition in durable history")
		}
	}()
	next, done := open()
	defer done()
	if !next.z.manager.ValidTarget("ws02") {
		t.Fatal("original binding did not restore")
	}
	postPanelWork(t, next, draft, 409, "STALE_TARGET", first)
	current := panelWorkHeaders(t, next).Get(key)
	if current == "" || first == current {
		t.Fatal("label survived reopening")
	}
	postPanelWork(t, next, draft, 409, "STALE_TARGET", first)
	// Existing unmarked clients retain their original create semantics.
	panelJSON(t, next, panelFixtureRequest(t, "POST", panelCollectionPath+"/ws02/destroy", `{"name":"通讯区","deleteHome":true}`), 200, "", nil)
	postPanelWork(t, next, draft, 202, "")
	if !next.z.manager.ValidTarget("ws02") {
		t.Fatal("unmarked client could no longer create")
	}
}
