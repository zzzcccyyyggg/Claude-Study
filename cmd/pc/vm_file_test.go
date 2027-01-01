package main

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmagent"
)

func TestVMFileOperands(t *testing.T) {
	for _, tc := range []struct {
		op          string
		args        []string
		path, guest string
		yes         bool
	}{
		{"放", []string{"素材/树/图.png", "输入/"}, "素材/树/图.png", "/home/dev/输入/图.png", false},
		{"放", []string{"--yes", "项目/a", "/home/dev/", "--yes"}, "项目/a", "/home/dev/a", true},
		{"put", []string{"工具箱/a", "--yes", "改名"}, "工具箱/a", "/home/dev/改名", true},
		{"放", []string{"成果/数据", "--", "-目录/"}, "成果/数据", "/home/dev/-目录/数据", false},
		{"取", []string{"--", "--yes"}, "", "/home/dev/--yes", false},
		{"取", []string{"-"}, "", "/home/dev/-", false},
		{"get", []string{"/home/dev/.pc/sync/盖掉之前/项目/a", "--yes"}, "", "/home/dev/.pc/sync/盖掉之前/项目/a", true},
	} {
		q, err := prepareVMFile(tc.op, tc.args)
		if err != nil || q.Path != tc.path || q.Guest != tc.guest || q.Yes != tc.yes {
			t.Fatalf("%q: got %+v, err %v", tc.args, q, err)
		}
		kind := "vm.files.get"
		if tc.path != "" {
			kind = "vm.files.put"
		}
		body, err := json.Marshal(q)
		if err != nil {
			t.Fatal(err)
		}
		got, err := station.DecodeFileRequest(kind, body)
		if err != nil || got != q {
			t.Fatalf("station rejected %s: %v", body, err)
		}
	}
}

func TestVMFileInvalidOperandsBeforeCopy(t *testing.T) {
	const usage = "用法：pc vm 放 [--yes] 素材/文件 虚拟机文件或目录/ | pc vm 取 [--yes] 虚拟机文件"
	check := func(op string, args ...string) {
		t.Helper()
		// An attempt to send even one invalid request would use a nil connection.
		err := runVMFile(&client{}, op, args, false)
		if pcExitCode(err) != 2 || err.Error() != usage {
			t.Fatalf("%s %q: %v", op, args, err)
		}
	}
	check("放", "素材/数据")
	check("取")
	check("取", "a", "b")
	check("get", "-y", "data")
	check("put", "--force", "素材/a", "b")
	check("放", "素材/a", "-data")
	check("unknown", "a")
	for _, shared := range []string{
		"素材", "素材/", "素材/a/", "/素材/a", "./素材/a", "普通/a", "素材/../a", "素材//a",
		"成果/CON.txt", "工具箱/COM¹", "项目/a*?", "项目/a.", "项目/x.传输中", "素材/.result-q.tmp/a",
		"素材/" + strings.Repeat("a/", 31) + "z", "素材/" + strings.Repeat("字", 86),
		"项目/" + strings.Repeat(strings.Repeat("x", 255)+"/", 4) + "a",
	} {
		check("放", shared, "out/")
	}
	for _, guest := range []string{
		"", ".", "..", "/tmp/x", "/home/dev2/x", "x//a", "x/./a", "x/../a", "a\\b",
		"nul\x00", "\xff", ".pc/file", ".pc/sync/盖掉之前", ".PC/sync/盖掉之前/旧", ".wscompute-replay/data",
		strings.Repeat("字", 86),
	} {
		check("取", guest)
		check("放", "素材/a", guest)
	}
	check("取", "dir/")
	check("放", "素材/a", ".pc/sync/盖掉之前/旧")
	check("放", "素材/a", "out//")
	check("放", "素材/a", "out/../")
}

// The guest target budget includes the stream verb, optional size, the
// /home/dev/ prefix, and a leaf appended to an explicit directory.
func TestVMFileGuestPathByteLimits(t *testing.T) {
	for _, put := range []bool{false, true} {
		op, prefix := "取", "get.sized:"
		if put {
			op, prefix = "放", "put.atomic:8589934592:"
		}
		base := strings.Repeat(strings.Repeat("文", 85)+"/", 3)
		last := strings.Repeat("a", 1024-len(prefix+"/home/dev/"+base))
		for _, extra := range []string{"", "x"} {
			leaf := last + extra
			args := []string{base + leaf}
			if put {
				args = []string{"素材/" + leaf, base}
			}
			q, err := prepareVMFile(op, args)
			if extra == "" && (err != nil || len(prefix+q.Guest) != 1024) || extra != "" && pcExitCode(err) != 2 {
				t.Fatalf("op %s extra %q, size %d: %v", op, extra, len(prefix+q.Guest), err)
			}
		}
	}
}

func TestVMFileReceiptShape(t *testing.T) {
	for _, raw := range []string{
		`null`, `[]`, `{}`, `{"path":"成果/a"}`, `{"bytes":1}`,
		`{"path":"成果/a","bytes":null}`, `{"path":"成果/a","bytes":false}`,
		`{"path":"成果/a","bytes":1.0}`, `{"path":"成果/a","bytes":"1"}`,
		`{"path":false,"bytes":1}`, `{"path":"成果/a","bytes":1,"renamed":1}`,
		`{"path":"成果/a","bytes":1,"renamed":null}`, `{"path":"成果/a","bytes":1,"bytes":0}`,
		`{"path":"成果/a","bytes":1,"PATH":"成果/b"}`, `{"path":"成果/a","bytes":1,"error":"copy"}`,
	} {
		if _, err := decodeVMFileResult([]byte(raw)); pcExitCode(err) != 1 {
			t.Fatalf("accepted %s", raw)
		}
	}
	out, err := decodeVMFileResult([]byte(`{"path":"成果/empty","bytes":0}`))
	if err != nil || out != (station.VMFileResult{Path: "成果/empty"}) {
		t.Fatalf("empty file %+v: %v", out, err)
	}
}

func TestVMFileSizeAndDestination(t *testing.T) {
	for _, put := range []bool{false, true} {
		q := station.VMFileRequest{Guest: "/home/dev/例"}
		dest := "成果/例"
		if put {
			q.Path, dest = "素材/例", q.Guest
		}
		for _, tc := range []struct {
			n    int64
			yes  bool
			want string
		}{
			{-1, true, ""}, {0, false, "0 B"}, {1023, false, "1023 B"}, {1536, false, "1.5 KB"},
			{100000000, false, "95.4 MB"}, {100000001, false, ""}, {100000001, true, "95.4 MB"},
			{8 << 30, true, "8.0 GB"}, {8<<30 + 1, true, ""},
		} {
			q.Yes = tc.yes
			out := station.VMFileResult{Path: dest, Bytes: tc.n}
			got, err := capturePCStdout(t, func() error { return reportVMFile(put, q, out, false) })
			if tc.want == "" {
				if got != "" || !errors.Is(err, errVMFileResult) {
					t.Fatalf("copied invalid size %+v: %q %v", tc, got, err)
				}
			} else if err != nil || !strings.HasSuffix(got, dest+"\n"+tc.want+"\n") {
				t.Fatalf("size %+v: %q %v", tc, got, err)
			}
		}
	}
	q := station.VMFileRequest{Guest: "/home/dev/a", Yes: true}
	for _, bad := range []string{"成果", "成果/", "成果/a/b", "成果/..", "素材/a", "成果/LPT1.txt", "成果/a.传输中", "成果/.result-x.tmp", "成果/\n"} {
		if err := reportVMFile(false, q, station.VMFileResult{Path: bad}, true); !errors.Is(err, errVMFileResult) {
			t.Fatalf("accepted %q", bad)
		}
	}
	for _, out := range []station.VMFileResult{{Path: "/home/dev/b"}, {Path: q.Guest, Renamed: true}} {
		if err := reportVMFile(true, q, out, true); !errors.Is(err, errVMFileResult) {
			t.Fatalf("accepted %+v", out)
		}
	}
}

func TestVMFileDisplayAndErrors(t *testing.T) {
	for _, tc := range []struct {
		kind, raw, want string
		code            int
	}{
		{"reply", `{"path":"成果/a\u202eb","bytes":4096,"renamed":true}`, "已保存到 成果/a?b\n4.0 KB（已使用新的安全文件名）\n", 0},
		{"reply", `{"path":"成果/a","bytes":100000001}`, "算力站回复的虚拟机文件结果不对", 1},
		{"reply", `{"path":"成果/a"}`, "算力站回复的虚拟机文件结果不对", 1},
		{"reply", `[]`, "本地算力站回复不对，稍后再试", 1},
		{"error", `{"code":"confirm","msg":"文件超过 100 MB，确认需要复制时加 --yes"}`, "文件超过 100 MB，确认需要复制时加 --yes", 1},
		{"error", `{"code":"offline","msg":"断开\u001b"}`, "断开?", 3},
		{"error", `{"code":"busy","msg":"其他任务忙"}`, "其他任务忙", 1},
	} {
		c := serveOne(t, func(m proto.Msg) proto.Msg {
			return proto.Msg{ID: m.ID, T: tc.kind, Body: json.RawMessage(tc.raw)}
		})
		got, err := capturePCStdout(t, func() error { return runVMFile(c, "取", []string{"data"}, false) })
		c.close()
		if pcExitCode(err) != tc.code || tc.code == 0 && got != tc.want || tc.code != 0 && (got != "" || err.Error() != tc.want) {
			t.Fatalf("%s: output %q err %v", tc.raw, got, err)
		}
	}
	a, b := net.Pipe()
	defer a.Close()
	go func() {
		defer b.Close()
		_, _ = proto.ReadMsg(b)
	}()
	c := &client{conn: a}
	err := runVMFile(c, "放", []string{"素材/a", "out/"}, false)
	if pcExitCode(err) != 3 || !strings.Contains(err.Error(), "pc ls") || c.next != 1 {
		t.Fatalf("disconnect %v, attempts %d", err, c.next)
	}
}

// Exercise the actual gate, station copy stream and guest file area. Only
// temporary roots and in-memory control/data connections are used.
func TestVMFileDirectoryRoundTrip(t *testing.T) {
	base, guest := t.TempDir(), t.TempDir()
	c := newTransferPipeWithGuest(t, base, guest, 64<<20, nil)
	source := filepath.Join(base, vmagent.DesktopDir, "素材", "例.bin")
	target := filepath.Join(guest, "目录", "例.bin")
	results := filepath.Join(base, vmagent.DesktopDir, "成果")
	collision := filepath.Join(results, "例.bin")
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		t.Fatal(err)
	}
	data := strings.Repeat("x", 1536)
	for name, body := range map[string]string{source: data, target: "old", collision: "preserve"} {
		if err := os.WriteFile(name, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := capturePCStdout(t, func() error { return runVMFile(c, "放", []string{"素材/例.bin", "目录/"}, false) })
	if err != nil || got != "已放到 /home/dev/目录/例.bin\n1.5 KB\n" {
		t.Fatalf("put %q, %v", got, err)
	}
	requireLocalBytes(t, target, data)
	got, err = capturePCStdout(t, func() error { return runVMFile(c, "取", []string{"目录/例.bin"}, true) })
	fields, clean := exactPCFields([]byte(got), "guest", "path", "bytes", "renamed")
	var out struct {
		station.VMFileResult
		Guest string `json:"guest"`
	}
	if err != nil || !clean || len(fields) != 4 || json.Unmarshal([]byte(got), &out) != nil || out.Guest != "/home/dev/目录/例.bin" || !out.Renamed || out.Bytes != 1536 || !strings.HasPrefix(out.Path, "成果/例-") || !strings.HasSuffix(out.Path, ".bin") {
		t.Fatalf("get %q, %v", got, err)
	}
	requireLocalBytes(t, collision, "preserve")
	requireLocalBytes(t, filepath.Join(base, vmagent.DesktopDir, filepath.FromSlash(out.Path)), data)
}
