package wxbridge

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestBridgeMemoryProcesses(t *testing.T) {
	processes := []MemoryProcess{
		{PID: "self", UID: 42, Cmdline: []byte("./wechat"), Rollup: "Pss: invalid"},
		{PID: "12", UID: 42, Cmdline: []byte("noop"), Rollup: "Pss: invalid", StatError: true},
		{PID: "13", UID: 42, Cmdline: []byte("noop"), Rollup: "Pss: invalid", CmdlineError: true},
		{PID: "14", UID: 42, Cmdline: []byte("noop"), Rollup: "Pss: invalid", RollupError: true},
		{PID: "15", UID: 0, Cmdline: []byte("chrome"), Rollup: "Pss: invalid"},
		{PID: "16", UID: 42, Cmdline: []byte("\x1c\x00\u3000"), Rollup: "Pss: invalid"},
		{PID: "17", UID: 42, Cmdline: []byte("wxbridge\x00chrome\x00orca"), Rollup: "Pss: 2048 kB"},
		{PID: "18", UID: 42, Cmdline: []byte("\xff\x00/usr/bin/wechat\u2005wxbridge"), Rollup: "Private: 99\rPss: 1010 kB\r\nPss: 90000"},
		{PID: "²", UID: 42, Cmdline: []byte("\x1c./wechat\x00chrome"), Rollup: "Pss: +1_4 kB"},
		{PID: "１９", UID: 42, Cmdline: []byte("orcad chrome"), Rollup: "Pss:\u3000３１７０ kB"},
		{PID: "20", UID: 42, Cmdline: []byte("Xvnc chrome"), Rollup: "Pss: 4096 kB"},
		{PID: "21", UID: 42, Cmdline: []byte("Thunar"), Rollup: "Pss: 5120 kB"},
		{PID: "22", UID: 42, Cmdline: []byte("diagnostic-marker"), Rollup: "Pss: 6144 kB"},
		{PID: "23", UID: 42, Cmdline: []byte("other"), Rollup: " Pss: 12345\nPss_Anon: 11111"},
	}
	f := MemoryFixture{UID: 42, Raw: &RawMemoryFixture{Processes: processes}}
	r, err := SummarizeMemory(f)
	want := map[string]int64{"微信": 1, "OCR 和本程序": 2, "Orca": 3, "Chrome": 4, "桌面": 5, "其他": 6}
	if err != nil || !reflect.DeepEqual(r.Groups, want) || r.PeakAnon != nil || r.PeakCurrent != nil || r.SuggestMax != 512 || len(r.Cgroup) != 0 {
		t.Fatal(r, err)
	}
	if !slices.Equal(r.Lines, []string{"按组件（MB）：微信 1，OCR 和本程序 2，Orca 3，Chrome 4，桌面 5，其他 6", "建议内存上限 512 MB（程序峰值 + 400 MB 余量，按 256 取整）"}) {
		t.Fatal(r.Lines)
	}
	raw, err := json.Marshal(r)
	if err != nil || strings.Contains(string(raw), "diagnostic-marker") || strings.Contains(string(raw), "Pss:") {
		t.Fatal("diagnostic leaked process detail")
	}
}

func TestBridgeMemoryCurrentAndSampler(t *testing.T) {
	current := MemoryObservation{Path: "0::/demo.slice/child/desktop\n", Directories: map[string]MemoryDirectory{
		"/demo.slice":               {Current: "1572864000", Max: "max", Stat: "anon 1073741824\u0085file 2097152\u2028anon 1073741825\nignored aa"},
		"/demo.slice/child/desktop": {Current: "invalid"},
	}}
	final := MemoryObservation{Path: "0::/group/sub", Directories: map[string]MemoryDirectory{
		"/group":     {Stat: "anon invalid"},
		"/group/sub": {Current: "6291456", Stat: "anon 3145728"},
	}}
	broken := MemoryObservation{Path: "0::/missing", Directories: map[string]MemoryDirectory{"/missing": {Current: "2147483648", Stat: "anon invalid"}}}
	f := MemoryFixture{Raw: &RawMemoryFixture{Current: current, Samples: []MemoryObservation{broken}, Final: &final}}
	r, e := SummarizeMemory(f)
	if e != nil || *r.PeakCurrent != 6 || *r.PeakAnon != 3 || r.SuggestMax != 1536 || r.Cgroup["anon"] != int64(1024) ||
		len(r.Lines) != 4 || r.Lines[1] != "demo.slice 现在 1500 MB（程序 1024、缓存 2），上限 不限 MB" ||
		r.Lines[2] != "这一轮里的峰值：占用 6 MB、其中程序 3 MB" {
		t.Fatal(r, e)
	}
	if v, ok := r.Cgroup["max"]; !ok || v != nil {
		t.Fatal(r.Cgroup)
	}
	f.Raw.Final = &broken
	if _, e := SummarizeMemory(f); e == nil {
		t.Fatal("malformed final sampler read")
	}
	f.Raw.Final = nil
	r, e = SummarizeMemory(f)
	if e != nil || *r.PeakCurrent != 1500 || *r.PeakAnon != 1024 {
		t.Fatal(r, e)
	}
}

func TestBridgeMemoryJSONAndBounds(t *testing.T) {
	const input = `{"uid":1000,"raw":{"processes":[{"pid":"12","uid":1000,"cmdline":"Y2hyb21lAA==","rollup":"Pss: 117760 kB"}],"current":{"path":"0::/laboratory/child","directories":{"/laboratory":{"current":"0"}}},"samples":[]}}`
	var f MemoryFixture
	if err := json.Unmarshal([]byte(input), &f); err != nil {
		t.Fatal(err)
	}
	r, e := SummarizeMemory(f)
	if e != nil || r.Groups["Chrome"] != 115 || len(r.Cgroup) != 1 || *r.PeakAnon != 0 || *r.PeakCurrent != 0 || r.SuggestMax != 768 ||
		r.Lines[1] != "laboratory 现在 None MB（程序 None、缓存 None），上限 不限 MB" {
		t.Fatal(r, e)
	}
	for _, bad := range []MemoryFixture{
		{UID: -1}, {Raw: &RawMemoryFixture{ListError: true}},
		{Processes: []ProcessSample{}, Raw: f.Raw}, {Samples: []MemorySample{}, Raw: f.Raw}, {Current: MemorySample{Max: "0"}, Raw: f.Raw},
		{Raw: &RawMemoryFixture{Final: &MemoryObservation{}}},
		{Raw: &RawMemoryFixture{Processes: []MemoryProcess{{PID: "1"}, {PID: "1"}}}},
		{Raw: &RawMemoryFixture{Processes: make([]MemoryProcess, 8193)}},
		{Raw: &RawMemoryFixture{Samples: make([]MemoryObservation, 4097)}},
	} {
		if _, e := SummarizeMemory(bad); e == nil {
			t.Fatal("invalid memory observation was accepted")
		}
	}
	for _, s := range []string{"Pss:", "Pss: -1", "Pss: 0__1", "Pss: 281474976710656", "Pss: bad\nPss: 1024"} {
		f.Raw.Processes[0].Rollup = s
		if _, e := SummarizeMemory(f); e == nil {
			t.Fatal(s)
		}
	}
	old, e := SummarizeMemory(MemoryFixture{UID: 1, Processes: []ProcessSample{{UID: 1, Cmdline: "chrome", Rollup: "Pss: 1024"}}})
	j, _ := json.Marshal(old)
	if e != nil || old.Groups["Chrome"] != 1 || strings.Contains(string(j), "lines") {
		t.Fatal(old, e)
	}
}
