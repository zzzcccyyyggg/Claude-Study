package main

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestPCImageArgsActions(t *testing.T) {
	const a, b = "素材/a.png", "素材/第 二张.JpEg"
	files := []labFile{{Name: "a.png"}, {Name: "第 二张.JpEg"}}
	for _, tc := range []struct {
		argv []string
		want pcCommand
	}{
		{[]string{"pc", "run", "图片批量", "转格式", "jpg", a, b},
			pcCommand{Op: "pc-image-batch", Task: "图片转格式", Params: []string{"jpg", a, b}}},
		{[]string{"pc", "--站", "2", "run", "图片批量", "转格式", "JpeG", a, b, "--bg"},
			pcCommand{Op: "pc-image-batch", Task: "图片转格式", Params: []string{"JpeG", a, b}, Slot: 2, Background: true}},
		{[]string{"pc", "run", "--bg", "图片批量", "改尺寸", "16", b, "--bg", a},
			pcCommand{Op: "pc-image-batch", Task: "图片改尺寸", Params: []string{"16", b, a}, Background: true}},
		{[]string{"pc", "--站", "3", "run", "--", "图片批量", "改尺寸", "8192", a, a},
			pcCommand{Op: "pc-image-batch", Task: "图片改尺寸", Slot: 3, Params: []string{"8192", a, a}}},
		{[]string{"pc", "--站", "1", "run", "图片批量", "裁剪", "0", "16777216", "1", "16777216", "--", b, a},
			pcCommand{Op: "pc-image-batch", Task: "图片裁剪", Slot: 1, Params: []string{"0", "16777216", "1", "16777216", b, a}}},
		{[]string{"pc", "run", "图片批量", "转格式", "PNG", nativeInput + "a.png", b},
			pcCommand{Op: "pc-image-batch", Task: "图片转格式", Params: []string{"PNG", nativeInput + "a.png", b}}},
	} {
		before := slices.Clone(tc.argv)
		for _, staged := range []bool{false, true} {
			got, err := parsePCInputs(tc.argv, files, staged)
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("%q staged=%t got %+v, %v, want %+v", tc.argv, staged, got, err, tc.want)
			}
			opts, paths, err := splitPCImageArgs(got.Task, got.Params)
			if err != nil || len(paths) != 2 || !slices.Equal(paths, got.Params[len(got.Params)-2:]) ||
				!slices.Equal(opts, got.Params[:len(got.Params)-2]) || cap(opts) != len(opts) {
				t.Fatalf("split %+v into %q, %q: %v", got, opts, paths, err)
			}
			got.Params[0] = "changed"
			if !slices.Equal(tc.argv, before) {
				t.Fatal("parsed command mutated argv")
			}
		}
	}
	// The separate one-image command retains its original path-first form.
	got, err := parsePCCommand([]string{"pc", "run", "图片改尺寸", nativeInput + "a.png", "1280"}, files[:1])
	if err != nil || got.Op != "compute" || got.Task != "图片改尺寸" || !slices.Equal(got.Params, []string{"1280"}) {
		t.Fatal(got, err)
	}
}

func TestPCImageArgsBinding(t *testing.T) {
	a, b := labFile{Name: "a.png", Data: []byte("first")}, labFile{Name: "b.JPG", Data: []byte("second")}
	files := []labFile{a, {Name: "忽略.txt"}, b}
	args := []string{"png", "素材/b.JPG", nativeInput + "a.png", "素材/改名.png", "素材/目录/a.png", "素材/b.JPG"}
	want := []labFile{b, a, {}, {}, b}
	bound, err := pcImageInputs("图片转格式", args, files)
	if err != nil || !reflect.DeepEqual(bound, want) {
		t.Fatalf("mapped %q to %+v: %v", args, bound, err)
	}
	argv := append([]string{"pc", "run", "图片批量", "转格式"}, args...)
	if _, err := parsePCCommand(argv, files); err != errNoTurn {
		t.Fatal("unresolved logical file used without a live station")
	}
	cmd, err := parsePCInputs(argv, files, true)
	if err != nil || cmd.Op != "pc-image-batch" || !slices.Equal(cmd.Params, args) {
		t.Fatal(cmd, err)
	}
	for _, supplied := range [][]labFile{nil, {b}, {{Name: "A.png"}, b}, {a, a, b}} {
		if got, err := pcImageInputs(cmd.Task, args, supplied); err != errNoTurn || got != nil {
			t.Fatalf("accepted ambiguous or missing inbound image %+v: %+v", supplied, got)
		}
		if _, err := parsePCInputs(argv, supplied, true); err != errNoTurn {
			t.Fatal("staged path fallback for missing receipt")
		}
	}
	// Like the original client, count source positions, not distinct files.
	argv = []string{"pc", "run", "图片批量", "改尺寸", "1280"}
	for i := 1; i <= 21; i++ {
		argv = append(argv, nativeInput+a.Name)
		cmd, err := parsePCInputs(argv, files, true)
		if i == 1 || i == 21 {
			if err != errNoTurn {
				t.Fatalf("accepted %d sources", i)
			}
		} else if err != nil || len(cmd.Params) != 1+i {
			t.Fatalf("rejected %d sources: %v", i, err)
		}
	}
}

func TestPCImageArgsValidation(t *testing.T) {
	const a, b = "素材/a.png", "素材/b.jpeg"
	files := []labFile{{Name: "a.png"}, {Name: "b.jpeg"}}
	reject := func(args ...string) {
		t.Helper()
		argv := append([]string{"pc", "run", "图片批量"}, args...)
		got, err := parsePCInputs(argv, files, true)
		if err != errNoTurn || !reflect.DeepEqual(got, pcCommand{}) {
			t.Fatalf("accepted %q: %+v, %v", argv, got, err)
		}
	}
	reject()
	reject("转格式")
	reject("放大", a, b)
	reject("图片转格式", "jpg", a, b)
	reject("改尺寸", a, b, "1280")
	reject("裁剪", "0", "1", "2", a, b)
	reject("转格式", "jpg", a, b, "--", "--bg")
	reject("转格式", "jpg", a, b, "-b")
	reject("改尺寸", "640", a, b, "--json")
	for _, value := range []string{"", "15", "8193", "+16", "016", "16.0", "16 ", "１２８０", "16\x00"} {
		reject("改尺寸", value, a, b)
	}
	for _, value := range []string{"", "bmp", "webp", ".jpg", " jpg", "png ", "jpe", "\xff"} {
		reject("转格式", value, a, b)
	}
	for i := 0; i < 4; i++ {
		values := []string{"16777217", "01", "1.2", "+1", "-1", ""}
		if i >= 2 {
			values = append(values, "0")
		}
		for _, value := range values {
			params := []string{"裁剪", "0", "0", "1", "1", a, b}
			params[i+1] = value
			reject(params...)
		}
	}
	for _, bad := range []string{
		"a.png", "/素材/a.png", "./素材/b.jpeg", "素材/../a.png", "素材//b.jpeg", "素材/./a.png", "素材/a.png/",
		"项目/a.png", "工具箱/a.png", "成果/b.jpeg", "data/transfer/out/a.png", "data/transfer/in/子/a.png",
		"素材/批次-1/a.png", "素材/子.传输中/a.png", "素材/CON .png", "素材/COM¹.jpg", "素材/AUX/图.jpg",
		"素材/a.*.jpg", "素材/dir./a.png", "素材/dir /a.png", "素材/a\nb.png", "素材/C:\\a.png",
		"素材/a.txt", "素材/a.png.exe", "素材/a.gif", "素材/a.tiff", "素材/a.svg",
		"素材/" + strings.Repeat("深", 86) + "/a.png", "素材/" + strings.Repeat("d/", 31) + "b.jpeg",
	} {
		reject("转格式", "jpg", a, bad)
	}
}
