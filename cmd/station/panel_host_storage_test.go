package main

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	"wscompute/workspace"
)

const storageReadPath = "/api/host/clean"

func storageReadFixture(t *testing.T, p *localPanel, in workspace.HostCleanInput) workspace.HostCleanScan {
	t.Helper()
	body, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	v, err := p.z.cleanup.Apply("scan", body, p.z.manager.List())
	if err != nil {
		t.Fatal(err)
	}
	return v.(workspace.HostCleanScan)
}

func storageRead(t *testing.T, p *localPanel) []byte {
	t.Helper()
	return panelRecord(t, p, panelFixtureRequest(t, "GET", storageReadPath, ""), 200).Body.Bytes()
}

func TestPanelHostStorageRead(t *testing.T) {
	f := newPanelComputeFixture(t, false)
	p := f.p
	const mib = 1 << 20
	q := workspace.HostCleanInput{
		Disk: &workspace.HostCleanRoot{FreeMB: 3072, TotalMB: 8192},
		Workspaces: map[string]workspace.HostCleanWorkspace{
			"ws01": {Entries: []workspace.HostCleanEntry{
				{Kind: "directory", Parent: "project", Name: "draft", Bytes: 150 * mib},
				{Kind: "directory", Parent: strings.Repeat("p", 150), Name: strings.Repeat("q", 150), Bytes: 200 * mib},
			}},
			"ws02": {Entries: []workspace.HostCleanEntry{{Kind: "directory", Name: "notes", Bytes: 99 * mib}}},
		},
	}
	for _, c := range "ihgfedcba" {
		q.DataDisks = append(q.DataDisks, workspace.HostCleanDrive{Name: "vd" + string(c), SizeMB: 8192})
	}
	original := storageReadFixture(t, p, q)
	if len(original.DataDisks) != 9 || len(original.Big) != 2 || len(original.Items) != 0 {
		t.Fatal("incorrect fixture")
	}
	rev := p.z.cleanup.Revision()
	body := storageRead(t, p)
	var v workspace.HostCleanScan
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatal(err)
	}
	if len(v.DataDisks) != 8 || v.DataDisks[0].Name != "vda" || v.DataDisks[7].Name != "vdh" {
		t.Fatalf("HTTP reported %d drives, expected the first eight", len(v.DataDisks))
	}
	if !reflect.DeepEqual(v.Big, []workspace.HostCleanBig{{WS: "ws01", Path: "project/draft", Bytes: 150 * mib}}) ||
		!reflect.DeepEqual(v.Homes, []workspace.HostCleanHome{{WS: "ws01", Bytes: 350 * mib}, {WS: "ws02", Bytes: 99 * mib}}) ||
		!reflect.DeepEqual(v.Disk, original.Disk) || v.Items == nil || len(v.Items) != 0 || v.Partial {
		t.Fatal("unexpected storage summary")
	}
	plain := p.z.panelAPI(&panelRequest{Method: "GET", Path: storageReadPath})
	if !reflect.DeepEqual(plain["data"], original) || !bytes.Equal(storageRead(t, p), body) || p.z.cleanup.Revision() != rev {
		t.Fatal("HTTP decoration changed the underlying scan or the CLI")
	}
}

func TestPanelHostStorageDisplayLimits(t *testing.T) {
	const tooLarge = int64(1 << 53)
	free, total := int64(0), tooLarge
	limit := strings.Repeat("p", 148) + "/" + strings.Repeat("n", 149) + "📁"
	kept := strings.Repeat("条", 198) + "📁"
	q := workspace.HostCleanScan{
		Disk: workspace.HostCleanDisk{FreeMB: &free, TotalMB: &total, ThresholdMB: -1},
		Items: []workspace.HostCleanItem{
			{ID: "ws01:caches", Group: "workspace", WS: "ws01", Label: "\x01" + kept + "x", Skipped: "合成\n原因", Checked: true, Bytes: tooLarge},
			{ID: "unknown", Group: "system", Checked: true},
			{ID: "journal", Group: "extra", Checked: true},
			{ID: "journal", Group: "system", WS: "ws09", Bytes: tooLarge - 1, Checked: true},
		},
		Big: []workspace.HostCleanBig{
			{WS: "ws01", Path: limit, Bytes: 104857600},
			{WS: "ws01", Path: limit + "x", Bytes: 104857600},
			{WS: "ws02", Path: "project/data", Bytes: tooLarge},
			{WS: "ws09", Path: "invalid-area", Bytes: 12},
		},
		Homes: []workspace.HostCleanHome{
			{WS: "ws02", Bytes: tooLarge}, {WS: "ws01", Bytes: 100},
			{WS: "ws01", Bytes: 80}, {WS: "ws02", Bytes: 0}, {WS: "ws09", Bytes: 1},
		},
		DataDisks: []workspace.HostCleanDataDisk{{Name: "not a disk"}, {Name: "vda", SizeMB: tooLarge}},
		Partial:   true,
	}
	for _, label := range []string{"", "/absolute", "../other", "project/..", "draft\n2", "draft\x7f", `C:\sample`} {
		q.Big = append(q.Big, workspace.HostCleanBig{WS: "ws01", Path: label})
	}
	v := panelStorageRead(q)
	if !v.Partial || v.Disk.FreeMB == nil || *v.Disk.FreeMB != 0 || v.Disk.TotalMB != nil || v.Disk.ThresholdMB != 4000 ||
		len(v.DataDisks) != 1 || v.DataDisks[0].Name != "vda" || v.DataDisks[0].SizeMB != nil {
		t.Fatal("invalid or unknown capacities were displayed")
	}
	if len(v.Items) != 2 || v.Items[0].Checked || v.Items[0].Skipped != "合成原因" || v.Items[0].Label != kept || v.Items[0].Bytes != 0 ||
		!v.Items[1].Checked || v.Items[1].WS != "" || v.Items[1].Bytes != tooLarge-1 {
		t.Fatal("wrong labels or item selection")
	}
	if len(v.Big) != 2 || v.Big[0].Path != limit || v.Big[1].Path != "project/data" || v.Big[1].Bytes != 0 ||
		!reflect.DeepEqual(v.Homes, []workspace.HostCleanHome{q.Homes[1], q.Homes[3]}) {
		t.Fatal("wrong path limit, order or per-workspace accounting")
	}
	if !q.Items[0].Checked || q.Items[0].Bytes != tooLarge || q.Big[2].Bytes != tooLarge {
		t.Fatal("modified scan input")
	}
	if got := storageText(strings.Repeat("x", 199) + "📁"); got != strings.Repeat("x", 199) {
		t.Fatal("split a UTF-16 pair")
	}
}

func TestPanelHostStorageDemo(t *testing.T) {
	p := newPanelComputeFixture(t, false).p
	if _, err := p.z.cleanup.Apply("scan", []byte(panelStorageSample), p.z.manager.List()); err != nil {
		t.Fatal(err)
	}
	var show panelStorageScan
	if err := json.Unmarshal(storageRead(t, p), &show); err != nil {
		t.Fatal(err)
	}
	if show.Partial || len(show.Homes) != 2 || len(show.Big) != 1 || len(show.DataDisks) != 1 ||
		show.Disk.FreeMB == nil || *show.Disk.FreeMB != 3600 || show.Disk.TotalMB == nil || *show.Disk.TotalMB != 20480 ||
		show.Big[0].Path != "project/示例资料" || show.Big[0].Bytes != 150<<20 || show.DataDisks[0].Name != "vdb" ||
		show.DataDisks[0].SizeMB == nil || *show.DataDisks[0].SizeMB != 32768 {
		t.Fatalf("storage demo inventory: %+v", show)
	}
	if len(show.Items) != 2 {
		t.Fatalf("changed demo cleanup selection: %+v", show.Items)
	}
	for _, item := range show.Items {
		if item.ID != "apt-cache" && item.ID != "journal" {
			t.Fatalf("unexpected cleanup option %q", item.ID)
		}
	}
}

func TestPanelHostStorageNoInventory(t *testing.T) {
	p := emptyPanelFixture(t)
	var got row
	if err := json.Unmarshal(storageRead(t, p), &got); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"homes", "big", "items", "dataDisks"} {
		if values, ok := got[field].([]any); !ok || len(values) != 0 {
			t.Fatal("expected an empty array", field)
		}
	}
	disk := got["disk"].(row)
	if disk["freeMB"] != nil || disk["totalMB"] != nil || disk["thresholdMB"] != float64(4000) || got["partial"] != false {
		t.Fatal("invented host observations")
	}
}

func TestPanelHostStorageUI(t *testing.T) {
	path, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is needed to execute the embedded storage view")
	}
	js, err := panelAssets.ReadFile("panel/panel.js")
	if err != nil {
		t.Fatal(err)
	}
	f := newPanelComputeFixture(t, false)
	q := workspace.HostCleanInput{
		Disk:      &workspace.HostCleanRoot{FreeMB: 4096, TotalMB: 8192},
		DataDisks: []workspace.HostCleanDrive{{Name: "vdb", SizeMB: 2048}},
		Workspaces: map[string]workspace.HostCleanWorkspace{
			"ws01": {Entries: []workspace.HostCleanEntry{{Kind: "directory", Parent: "project", Name: "draft", Bytes: 150 << 20}}},
		},
	}
	storageReadFixture(t, f.p, q)
	first := storageRead(t, f.p)
	q.Partial = true
	q.AptBytes = 2 << 20
	q.Workspaces["ws02"] = workspace.HostCleanWorkspace{Journal: &workspace.HostCleanJournal{Bytes: 1 << 20}}
	storageReadFixture(t, f.p, q)
	second := storageRead(t, f.p)
	var script bytes.Buffer
	script.WriteString(`"use strict";
const assert=require("node:assert/strict");
const document={createElement(tag){
  return {tagName:tag.toUpperCase(),className:"",children:[],
    append(...children){this.children.push(...children)},
    setAttribute(k,v){this[k]=String(v)},
    set innerHTML(v){throw Error("markup is not a display label")}
  };
}};
let screen;
function show(title,...rows){ assert.equal(title,"主机空间"); screen=rows; }
const read=()=>{const values=[];function visit(o){if(typeof o==="object"){values.push(o);o.children.forEach(visit)}else values.push(String(o))}screen.forEach(visit);return values};
const labels=()=>read().filter(x=>typeof x==="string").join(" ");
const fields=tag=>read().filter(x=>x.tagName===tag);
`)
	for _, pair := range [][2]string{
		{"const node =", "function icon("},
		{"function field(", "function form("},
		{"function storageView(", "async function runtime("},
	} {
		start, end := bytes.Index(js, []byte(pair[0])), bytes.Index(js, []byte(pair[1]))
		if start < 0 || end <= start {
			t.Fatal("missing embedded storage helper", pair)
		}
		script.Write(js[start:end])
	}
	script.WriteString("const initial=")
	script.Write(first)
	script.WriteString(";\nconst partial=")
	script.Write(second)
	script.WriteString(`;
storageView(initial);
assert.equal(fields("METER").length,1);
assert.equal(fields("METER")[0].value,4096);
assert.equal(fields("METER")[0].max,8192);
assert(labels().includes("project/draft"),"large directories missing");
assert(labels().includes("ws01") && labels().includes("150 MiB"));
assert(labels().includes("vdb") && labels().includes("2,048 MiB"));
assert(labels().includes("没有可清理"));
assert.equal(fields("INPUT").length,0);
assert.equal(fields("BUTTON").length,0);
storageView(partial);
assert(labels().includes("不完整"));
const inputs=fields("INPUT");
assert.deepEqual(inputs.map(o=>[o.type,o.checked,o.disabled]),[["checkbox",true,false],["checkbox",false,true]]);
assert.equal(fields("BUTTON").length,1);
assert(labels().includes("没有 Orca 的新库"));
storageView({...initial,big:[{ws:"ws01",path:"资料/<一季度>",bytes:150*1048576}]},{results:[{ok:true,id:"apt-cache",bytes:2097152}]});
assert(labels().includes("资料/<一季度>") && labels().includes("模拟释放 2 MiB"));
storageView({disk:null,homes:[],big:[],items:[],dataDisks:[],partial:false});
assert(!/undefined|null|NaN|project|vdb/.test(labels()));
assert(labels().includes("没有根分区容量记录"));
assert.equal(fields("METER").length,0);
`)
	cmd := exec.CommandContext(t.Context(), path, "-")
	cmd.Stdin = &script
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("panel storage display: %v\n%s", err, out)
	}
}
