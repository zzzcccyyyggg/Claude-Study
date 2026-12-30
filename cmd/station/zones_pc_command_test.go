package main

import (
	"bytes"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestParsePCCommand(t *testing.T) {
	const a = "data/transfer/in/第一 份.txt"
	const b = "data/transfer/in/-第二份.csv"
	files := []labFile{{Name: "第一 份.txt"}, {Name: "-第二份.csv"}}
	digest := strings.Repeat("aB", 32)
	for _, tc := range []struct {
		argv  []string
		files []labFile
		want  pcCommand
	}{
		{[]string{"pc", "run", "自检"}, nil, pcCommand{Op: "compute", Task: "自检"}},
		{[]string{"pc", "--站", "3", "run", "--bg", "工具自检", "--bg"}, nil, pcCommand{Op: "compute", Task: "工具自检", Slot: 3, Background: true}},
		{[]string{"pc", "--站", "1", "run", "--", "ZIP打包", a, b}, files, pcCommand{Op: "compute", Task: "ZIP打包", Slot: 1}},
		{[]string{"pc", "--站", "2", "run", "ZIP打包", a, "--bg", b}, files, pcCommand{Op: "compute", Task: "ZIP打包", Slot: 2, Background: true}},
		{[]string{"pc", "run", "文件校验", a, digest, "--bg"}, files[:1], pcCommand{Op: "compute", Task: "文件校验", Params: []string{digest}, Background: true}},
		{[]string{"pc", "run", "表格查询", b, "--", "-- note\nSELECT 1"}, files[1:], pcCommand{Op: "compute", Task: "表格查询", Params: []string{"-- note\nSELECT 1"}}},
		{[]string{"pc", "run", "表格查询", b, "-", "--bg"}, files[1:], pcCommand{Op: "compute", Task: "表格查询", Params: []string{"-"}, Background: true}},
		{[]string{"pc", "wait", "job-12_AB"}, files, pcCommand{Op: "wait", Job: "job-12_AB"}},
		{[]string{"pc", "--站", "3", "cancel", strings.Repeat("9", 64)}, nil, pcCommand{Op: "cancel", Job: strings.Repeat("9", 64), Slot: 3}},
	} {
		before := slices.Clone(tc.argv)
		got, err := parsePCCommand(tc.argv, tc.files)
		if err != nil || !reflect.DeepEqual(got, tc.want) || !slices.Equal(before, tc.argv) {
			t.Fatalf("%q: got %+v %v, want %+v", tc.argv, got, err, tc.want)
		}
		if len(got.Params) > 0 {
			got.Params[0] = "changed"
			if !slices.Equal(before, tc.argv) {
				t.Fatal("parameters alias the request")
			}
		}
	}
}

func TestParsePCCommandRefusesInvalidRequests(t *testing.T) {
	reject := func(args []string, files ...labFile) {
		t.Helper()
		got, err := parsePCCommand(args, files)
		if err != errNoTurn || !reflect.DeepEqual(got, pcCommand{}) {
			t.Fatalf("accepted %q with %v: %+v, %v", args, files, got, err)
		}
	}
	for _, argv := range [][]string{
		nil, {"pc"}, {"pc", "run"}, {"pc run 自检"}, {"PC", "run", "自检"},
		{"/usr/local/bin/pc", "run", "自检"}, {"pc", "--站", "2", "run"},
		{"pc", "--站", "1", "--站", "1", "run", "自检"}, {"pc", "run", "--站", "1", "自检"},
		{"pc", "--bg", "run", "自检"}, {"pc", "run", "--bg"}, {"pc", "run", "--"},
		{"pc", "run", "--bg=true", "自检"}, {"pc", "run", "自检", "-b"},
		{"pc", "run", "自检", "--", "--bg"}, {"pc", "run", "自检", "额外参数"},
		{"pc", "run", "未知任务"}, {"pc", "exec", "自检"}, {"pc", "script", "自检"},
		{"pc", "wait", "vm-1"}, {"pc", "wait", ""}, {"pc", "cancel", "a/b"},
		{"pc", "wait", "--bg"}, {"pc", "wait", "job", "--bg"}, {"pc", "wait", strings.Repeat("x", 65)},
		{"pc", "cancel", "任务"}, {"pc", "cancel", "x\n"}, {"pc", "--站", "3", "cancel"},
	} {
		reject(argv)
	}
	for _, slot := range []string{"", "0", "4", "02", "+1", " 2", "1 ", "一", "３"} {
		reject([]string{"pc", "--站", slot, "run", "自检"})
	}
	a, b := labFile{Name: "a.csv"}, labFile{Name: "b.csv"}
	const pa, pb = "data/transfer/in/a.csv", "data/transfer/in/b.csv"
	for _, value := range []string{"a.csv", "A.csv", "素材/a.csv", "data/transfer/in/A.csv", pb, pa + " ", "./" + pa, "/" + pa, "data/transfer/in/../in/a.csv"} {
		reject([]string{"pc", "run", "文件校验", value}, a)
	}
	reject([]string{"pc", "run", "自检"}, a)
	reject([]string{"pc", "run", "ZIP打包", pa})
	reject([]string{"pc", "run", "ZIP打包", pa}, a, b)
	reject([]string{"pc", "run", "ZIP打包", pb, pa}, a, b)
	reject([]string{"pc", "run", "ZIP打包", pa, pb}, a)
	reject([]string{"pc", "run", "ZIP打包", pa, pa}, a, a)
	reject([]string{"pc", "run", "ZIP打包", pa, nativeInput + "A.csv"}, a, labFile{Name: "A.csv"})
	reject([]string{"pc", "run", "ZIP打包", nativeInput + "ı.txt", nativeInput + "i.txt"}, labFile{Name: "ı.txt"}, labFile{Name: "i.txt"})
	reject([]string{"pc", "run", "文件校验", pa, strings.Repeat("g", 64)}, a)
	reject([]string{"pc", "run", "表格查询", pa, pb}, a)
	reject([]string{"pc", "run", "表格查询", pa, "select 1\x00"}, a)
	reject([]string{"pc", "run", "表格查询", pa, "\xff"}, a)
	reject([]string{"pc", "run", "表格查询", pa, "-- note\nSELECT 1"}, a)
	for _, bad := range []string{"", ".", "..", "../a", "old/b.txt", "COM1.txt", "CON", "a.", "a\\b", "a*", "a:b", "a\tb"} {
		reject([]string{"pc", "run", "文件校验", nativeInput + bad}, labFile{Name: bad})
	}
}

func TestParsePCCommandEditList(t *testing.T) {
	csv := []byte("源视频,起点,时长\na.mp4,0,1\n")
	files := []labFile{{Name: "清单.csv", Data: bytes.Clone(csv)}, {Name: "a.mp4"}}
	args := []string{"pc", "run", "按剪辑单渲染", "data/transfer/in/清单.csv"}
	c, err := parsePCCommand(args, files)
	if err != nil || c.Task != "按剪辑单渲染" || len(c.Params) != 0 || !bytes.Equal(files[0].Data, csv) {
		t.Fatal(c, err, files)
	}
	for _, set := range [][]labFile{nil, files[:1], {files[0], {Name: "b.mp4"}}} {
		if _, e := parsePCCommand(args, set); e != errNoTurn {
			t.Fatal("unbound edit list", e)
		}
	}
	if _, e := parsePCCommand(append(args, "data/transfer/in/a.mp4"), files); e != errNoTurn {
		t.Fatal("unexpected additional file", e)
	}
}

func TestParsePCCommandZIPUppercase(t *testing.T) {
	if len(pcUpperExpansions) != 102 {
		t.Fatalf("unexpected Unicode expansion count %d", len(pcUpperExpansions))
	}
	for _, pair := range [][2]string{
		{"straße", "STRASSE"}, {"ﬃ", "ffi"}, {"ǰ", "J\u030c"}, {"և", "ԵՒ"},
		{"ΐ", "Ι\u0308\u0301"}, {"ᾴ", "ΆΙ"}, {"ŉ", "ʼN"}, {"ﬅ", "st"},
	} {
		a, b := pair[0]+".txt", pair[1]+".TXT"
		if pcZIPKey(a) != strings.ToUpper(b) {
			t.Fatalf("wrong key for %q: %q", a, pcZIPKey(a))
		}
		zip := func(second string) error {
			_, err := parsePCCommand([]string{"pc", "run", "ZIP打包", nativeInput + a, nativeInput + second}, []labFile{{Name: a}, {Name: second}})
			return err
		}
		if zip(b) != errNoTurn || zip("x"+b) != nil {
			t.Fatalf("incorrect ZIP collision check %q and %q", a, b)
		}
	}
}
