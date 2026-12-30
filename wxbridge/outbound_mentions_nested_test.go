package wxbridge

import (
	"bytes"
	"strings"
	"testing"
)

func TestNestedMentionPlanning(t *testing.T) {
	const text = "data/transfer/out/第一组/小结.txt transfer/out/未交付.md " +
		"transfer/out/第一组/小结.txt transfer/out/%E7%AC%AC%E4%BA%8C%E7%BB%84%2F明细.csv transfer/out/第四组/附件.pdf"
	plan, many := PlanReplyMentions("甲", text, []string{"小结.txt", "明细.csv"}, nil)
	if len(plan) != 3 || len(many) != 0 {
		t.Fatal(plan, many)
	}
	for k, label := range []string{"第一组/小结.txt", "未交付.md", "第二组/明细.csv"} {
		d := plan[k]
		if d.Status != "drop" || d.Reason != "not-found" || d.Name != label || d.Peer != "甲" || d.ID != "" {
			t.Fatal(d)
		}
	}
	old, _ := PlanDirectoryMentions("甲", text, nil, nil)
	if len(old) != 1 || old[0].Name != "未交付.md" {
		t.Fatal(old)
	}
	for _, item := range []string{"transfer/out/已有.txt/out/同名.txt", "transfer/out/已有.txt%2Fout%2F同名.txt", "transfer/out%2f已有.txt/out/同名.txt"} {
		plan, _ := PlanReplyMentions("甲", item, []string{"已有.txt", "同名.txt"}, nil)
		if len(plan) != 1 || plan[0].Reason != "not-found" || plan[0].Name != "已有.txt/out/同名.txt" {
			t.Fatal("nested prefix or inner marker selected a file", item, plan)
		}
	}
	plan, _ = PlanReplyMentions("甲", "transfer/out/目录/同名.txt out/同名.txt transfer/out/已交付.pdf", []string{"同名.txt"}, []string{"已交付.pdf"})
	if len(plan) != 2 || plan[0].Status != "candidate" || plan[0].Name != "同名.txt" || plan[1].Reason != "not-found" {
		t.Fatal(plan)
	}
}

func TestNestedMentionLabelSafety(t *testing.T) {
	for _, name := range []string{"/a.txt", "a//b.txt", "../b.txt", "a/../b.txt", "a/.x/b.txt", "a./b.txt",
		"a/secret/x.txt", "a/credential.txt", "token/b.txt", "a/id_key.txt", "a/key.pem", "a/COn.txt",
		"ab/b:c.txt", "a/b\\c.txt", "a/b\n.txt", "a/\u202ec.txt", "文档/" + strings.Repeat("甲", 70) + ".txt",
		"a/%2E%2E/x.txt", "a/b", "a/b.notallowed", "a/b.中文", "a/ b.txt", "a/\ufffd.txt"} {
		var j FileJournal
		if NestedMissingLabel(name) || j.Record(epoch, false, name, "not-found") {
			t.Fatal(name)
		}
	}
	const unsafe = "transfer/out/../out/a.txt transfer/out/secret/a.txt transfer/out/a%2F%2E%2E%2Fb.md transfer/out/dir/a.pem"
	if plan, _ := PlanReplyMentions("甲", unsafe, []string{"a.txt"}, nil); len(plan) != 0 {
		t.Fatal(plan)
	}
}

func TestNestedMentionJournalOnly(t *testing.T) {
	const label = "汇总/第 1 组/日报.txt"
	var j, loaded FileJournal
	if !NestedMissingLabel(label) || VisibleOutputName(label) || nativeSafeName(label) ||
		PlanGet("甲", label, []string{"日报.txt"}).Status != "held" {
		t.Fatal("path became a transferable name")
	}
	if j.Record(epoch, true, label, "not-found") || j.Record(epoch, false, label, "queued") || j.Record(epoch, false, label, "sent") ||
		!j.Record(epoch, false, label, "not-found") {
		t.Fatal("journal accepted a non-diagnostic path")
	}
	raw, err := j.NativeFiles()
	if err != nil || loaded.LoadNativeFiles(raw) != nil || j.Text(epoch) != loaded.Text(epoch) || !strings.Contains(j.Text(epoch), label+"」out/ 里没有") {
		t.Fatal(string(raw), err)
	}
	for _, pair := range [][2]string{{"not-found", "sent"}, {"out", "in"}, {label, "../日报.txt"}, {label, "目录/token.txt"}} {
		bad := bytes.Replace(raw, []byte(pair[0]), []byte(pair[1]), 1)
		if loaded.LoadNativeFiles(bad) == nil || j.Text(epoch) != loaded.Text(epoch) {
			t.Fatal("unsafe import changed journal", string(bad))
		}
	}
}
