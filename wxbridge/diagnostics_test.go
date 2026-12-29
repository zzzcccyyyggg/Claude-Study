package wxbridge

import (
	"reflect"
	"testing"
)

func TestDiagnosticSelectionAndWindow(t *testing.T) {
	for input, want := range map[string][]string{
		"4、5，9 4": {"calibrate", "probe", "read"},
		"459":     {"calibrate", "probe", "read"},
		"12 13":   {"mem", "report"},
		"14":      {"env", "calibrate"},
		"２":       {"ocrtest"},
		"١٢":      {"mem"},
	} {
		v, e := DiagnosticSteps(input)
		if e != nil || !reflect.DeepEqual(v, want) {
			t.Fatal(input, v, e)
		}
	}
	for _, s := range []string{"", "0", "1.5", "3,0", "110", "a", "-2", "4x9"} {
		if _, e := DiagnosticSteps(s); e == nil {
			t.Fatal(s)
		}
	}
	for _, x := range []struct {
		w            int
		text, expect string
	}{
		{599, "搜索 LOGIN", "登录界面"}, {600, "搜索 LOGIN", "主界面"},
		{599, "Search", "未知"}, {600, "Ｓｅａｒｃｈ", "主界面"}, {711, "仅 传 输 文件", "登录界面"},
	} {
		if got := WindowState([]string{x.text}, x.w); got != x.expect {
			t.Fatal(x, got)
		}
	}
}
func TestDiagnosticMention(t *testing.T) {
	s := "测试 @A甲\u2005 ②。"
	got := InspectMention(s, "a甲")
	if !got.Found || !got.Attached || !reflect.DeepEqual(got.Separator, []int{8197, 32}) {
		t.Fatal(got)
	}
	if !reflect.DeepEqual(MentionShape(s), []string{"L", "L", "S:8197", "S:32", "N", "P:12290"}) {
		t.Fatal(MentionShape(s))
	}
	if !InspectMention("测试小助手", "小助手").NameWithoutAt {
		t.Fatal("name without @")
	}
	if MentionShape("无") != nil || MentionShape("@") == nil || len(MentionShape("@12345678901234567")) != 16 {
		t.Fatal("shape")
	}
}
func TestDiagnosticNotifications(t *testing.T) {
	events := []NotifyEvent{
		{0, 0, "第 一条"}, {12, 42, "第\u200b 一条  \r\n"}, {33, 0, "[2条]"}, {48, 0, "[3 MESSAGES]"},
		{55, 0, "第二条"}, {501, 0, "第一条"}, {3999, 0, "第二条"}, {4000, 0, "第二条"},
	}
	r, e := SummarizeNotifications(events, []string{"第 一条", "第二条"})
	if e != nil || r.Complete != 4 || r.Merged != 2 || r.Received != 7 || r.IDs[1] != 42 || r.IDs[2] != 3 || r.EndMS != 4000 {
		t.Fatal(r, e)
	}
	if _, e = SummarizeNotifications([]NotifyEvent{{AtMS: 99}, {AtMS: 1}}, nil); e == nil {
		t.Fatal("reversed clock")
	}
	if empty, e := SummarizeNotifications(nil, nil); e != nil || empty.EndMS != 180000 || empty.Received != 0 {
		t.Fatal(empty, e)
	}
}

func TestDiagnosticMemory(t *testing.T) {
	f := MemoryFixture{UID: 1000, Processes: []ProcessSample{
		{1000, "./wechat\x00chrome", "Pss: 1000 kB"},
		{1000, "WeChatAppEx", "Rss: 999 kB\nPss: 1048 kB\nPss_Anon: 1048 kB"},
		{1001, "WeChatAppEx", "Pss: 1048576 kB"},
		{1000, "wxbridge chrome", "Pss: 2048 kB"},
		{1000, "Xvnc", "Pss: 1024 kB"},
		{1000, "", "Pss: 1024 kB"},
		{1000, "other", "Pss: 1024 kB"},
	}}
	r, e := SummarizeMemory(f)
	if e != nil || r.Groups["微信"] != 2 || r.Groups["OCR 和本程序"] != 2 || r.Groups["桌面"] != 1 || r.Groups["其他"] != 1 || r.PeakAnon != nil || r.SuggestMax != 512 {
		t.Fatal(r, e)
	}
	f.Current = MemorySample{"0::/demo.slice/test", "1258291200", "max", "  anon 1073741824\nfile 2097152"}
	f.Samples = []MemorySample{{Path: "0::/demo.slice/temp", Current: "1572864000", Stat: "anon 1258291200"}, {Path: "0::/demo.slice", Stat: "anon bad"}}
	r, e = SummarizeMemory(f)
	if e != nil || r.Cgroup["max"] != nil || r.Cgroup["slice"] != "demo.slice" || r.Cgroup["anon"] != int64(1024) || r.Cgroup["file"] != int64(2) || *r.PeakAnon != 1200 || *r.PeakCurrent != 1500 || r.SuggestMax != 1792 {
		t.Fatal(r, e)
	}
	f.Current.Current = "-1"
	if _, err := SummarizeMemory(f); err == nil {
		t.Fatal("negative reading")
	}
}
