package wxbridge

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestMentionOriginalAndDecoded(t *testing.T) {
	names := []string{"a.txt", "a.txt.bak", "摘 要.txt", "a+b.csv", "长.md.txt"}
	text := "50% layout/a.txt. (transfer/out/%E6%91%98%20%E8%A6%81.txt) out/a.txt.bak \n out/a+b.csv transfer/out/长.md\n .txt transfer/out/无.txt， transfer/out/无.txt"
	found, missing := FindMentions(text, names)
	if !WantsFiles(text) || !HasNamedOutput(text) || !slices.Equal(found, []string{"a.txt.bak", "a+b.csv", "长.md.txt", "摘 要.txt"}) || !slices.Equal(missing, []string{"无.txt"}) {
		t.Fatal(found, missing)
	}
	if WantsFiles("layout/a.txt -out/a.txt .out/a.txt _out/a.txt") || !WantsFiles("见out%2fa.txt") || HasNamedOutput("out/a.txt transfer/out/长.abcdefghi") || !HasNamedOutput("transfer/out%2fa.txt") {
		t.Fatal("preflight or explicit mention")
	}
	if got, _ := FindMentions("out/摘\n  要.txt out/摘\x1c要.txt", names); !slices.Equal(got, []string{"摘 要.txt"}) {
		t.Fatal(got)
	}
}

func TestMentionAmbiguityAndPrivateMetadata(t *testing.T) {
	o := NewOutbound(true)
	for _, sample := range []struct {
		q     string
		names []string
	}{
		{"out/ab.txt", []string{"a b.txt", "ab.txt"}},
		{"out/a.txt", []string{"a.txt", "a.txt"}},
		{"out/a%20b.txt", []string{"a%20b.txt", "a b.txt"}},
	} {
		var files []Attachment
		for _, n := range sample.names {
			files = append(files, Attachment{Name: n, Data: []byte("fixture")})
		}
		if got := o.Mentions(epoch, "甲", sample.q, files); len(got) != 0 {
			t.Fatal(got)
		}
	}
	names := []string{"safe.txt", "token-safe.txt", "../dir.txt"}
	d := PlanGet("甲", "safe", names)
	if d.Reason != "ambiguous" || !slices.Equal(d.Choices, []string{"safe.txt"}) {
		t.Fatal(d)
	}
	if got := PlanGet("甲", "", names); got.Reason != "list" || len(got.Choices) != 1 {
		t.Fatal(got)
	}
	if got := PlanGet("甲", "../dir.txt", names); got.Status != "held" {
		t.Fatal(got)
	}
	plan := PlanMentions("甲", "out/token-safe.txt transfer/out/key.pem transfer/out/dir/b.txt", names)
	raw, _ := json.Marshal(plan)
	if len(plan) != 1 || plan[0].Status != "held" || strings.Contains(string(raw), "token") || len(o.pending) != 0 {
		t.Fatal(plan)
	}
}

func TestMentionCapAndGetLegacy(t *testing.T) {
	names := []string{"a.txt", "b.txt", "c.txt", "d.txt"}
	got := PlanMentions("甲", "out/a.txt out/b.txt out/d.txt out/c.txt transfer/out/1.md transfer/out/2.md transfer/out/3.md transfer/out/4.md", names)
	if len(got) != 4 || got[0].Reason != "many" || len(got[0].Choices) != 4 || got[3].Name != "3.md" {
		t.Fatal(got)
	}
	if got := PlanMentions("", "out/a.txt", names); len(got) != 1 || got[0].Reason != "invalid-peer" {
		t.Fatal(got)
	}
	if name, _ := MatchOutput("σος-1.md", []string{"ΣΟΣ-1.md"}); name != "ΣΟΣ-1.md" {
		t.Fatal(name)
	}
	if name, _ := MatchOutput("Ｆ.txt", []string{"F.txt"}); name != "" {
		t.Fatal(name)
	}
	if name, _ := MatchOutput("i\u0307.md", []string{"İ.md", "i.md"}); name != "İ.md" {
		t.Fatal(name)
	}
	o := NewOutbound(true)
	files := []Attachment{{Name: "ſ.txt", Data: []byte("fixture")}}
	if d := o.Get(epoch, "甲", "s.txt", files); d.Reason != "not-found" {
		t.Fatal(d)
	}
	if d := o.GetLegacy(epoch, "甲", "s.txt", files); d.Status != "queued" {
		t.Fatal(d)
	}
}

func TestMentionRecentClockAndManualRequest(t *testing.T) {
	o := NewOutbound(true)
	files := []Attachment{{Name: "a.txt", Data: []byte("first")}}
	now := epoch.Truncate(time.Second)
	if d := o.Get(now.Add(900*time.Millisecond), "甲", "a", files); d.Status != "queued" {
		t.Fatal(d)
	}
	check := func(at time.Time, want string) {
		t.Helper()
		got := o.Mentions(at, "甲", "out/a.txt", files)
		if len(got) != 1 || got[0].Status != want {
			t.Fatal(got)
		}
	}
	check(now.Add(599*time.Second), "drop")
	check(now.Add(600*time.Second), "queued")
	files[0].Data = []byte("second")
	check(now.Add(601*time.Second), "queued")
	if d := o.Get(now.Add(602*time.Second), "甲", "a", files); d.Status != "queued" {
		t.Fatal(d)
	}
	files[0].Data = []byte("password=synthetic-value")
	check(now.Add(603*time.Second), "held")
}
