package wxbridge

import (
	"strings"
	"testing"
	"time"
)

func TestMediaArrivalUnchangedSuffix(t *testing.T) {
	for _, tc := range []struct {
		name  string
		merge bool
	}{
		{"same", true}, {"added", false}, {"changed", false}, {"intervening", false},
		{"nested", true}, {"legacy", false}, {"revoked", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := testBridge(t)
			b.SetLegacyMediaArrival(tc.name == "legacy")
			s := &inboundTimedIntake{now: epoch}
			b.SetIntake(s)
			read := func(events []Event) []Result {
				t.Helper()
				_, out, stopped, _, err := b.ObserveGuardedAt(s.now, s.now, "主控", events, false, nil, -1)
				if stopped || err != nil {
					t.Fatal(stopped, err)
				}
				return out
			}
			rows := []Event{{Side: "R", Text: "旧答复"}}
			read(rows)
			rows = append(rows, Event{Side: "L", OCR: "a.txt", Fetch: &FetchInput{Kind: "file", Name: "a.txt", Data: []byte("a")}})
			if out := read(rows); len(out) != 1 || out[0].Action != "buffer" {
				t.Fatal(out)
			}
			s.now = s.now.Add(9 * time.Second)
			seen := s.now
			rows = append(rows, retryBubble("img"))
			if tc.name == "nested" {
				rows = append(rows, retryBubble("more"))
			}
			if tc.name == "intervening" {
				rows = append(rows, Event{Side: "R", Text: "原行"})
			}
			if tc.name != "added" {
				rows = append(rows, direct("@codex 打包"))
			}
			if out := read(rows); len(out) != 1 || out[0].Action != "retry" {
				t.Fatal(out)
			}
			switch tc.name {
			case "added":
				rows = append(rows, direct("@codex 打包"))
			case "changed":
				rows[len(rows)-1].Text = "@codex 请打包"
			case "intervening":
				rows[3].Text = "替代行"
			case "revoked":
				s.off = true
			case "nested":
				if out := read(rows); len(out) != 2 || out[0].Reason != "not-fetched" || out[1].Action != "retry" {
					t.Fatal(out)
				}
			}
			got := read(rows)
			if len(got) != 2 || got[0].Reason != "not-fetched" {
				t.Fatal(got)
			}
			if tc.merge {
				if got[1].Action != "buffer" || len(got[1].Before) != 0 || len(b.Flush(seen.Add(3*time.Second), false)) != 0 {
					t.Fatal(got)
				}
				out := b.Flush(seen.Add(3*time.Second+1), false)
				if len(out) != 1 || out[0].Body != "打包 data/transfer/in/a.txt" || !out[0].SeenAt.Equal(seen) {
					t.Fatal(out)
				}
			} else if got[1].Action != "forward" || len(got[1].Before) != 1 || len(got[1].Before[0].Attachments) != 1 ||
				len(got[1].Attachments) != 0 || !got[1].SeenAt.Equal(s.now) {
				t.Fatal(got)
			}
			if out := read(rows); len(out) != 0 || len(s.tries) != 1 {
				t.Fatal("committed twice", out, s.tries)
			}
		})
	}
}

func TestMediaArrivalDoesNotRenewConfirmation(t *testing.T) {
	b := testBridge(t)
	s := &inboundTimedIntake{now: epoch}
	b.SetIntake(s)
	if r := b.HandleSelected(epoch, Event{Side: "L", Title: "主控", OCR: "上一条待核实原文"}); r.Reason != "pending" {
		t.Fatal(r)
	}
	s.now = epoch.Add(10*time.Minute - time.Second)
	old := Event{Side: "R", Text: "旧答复"}
	b.ObserveSelected(s.now, "主控", []Event{old}, false)
	rows := []Event{old, retryBubble("m"), direct("/确认")}
	_, first := b.ObserveSelected(s.now, "主控", rows, false)
	if len(first) != 1 || first[0].Action != "retry" {
		t.Fatal(first)
	}
	_, next := b.ObserveSelected(s.now, "主控", rows, false)
	if len(next) != 2 || next[1].Action != "reply" || next[1].Command != "confirm" ||
		strings.Contains(next[1].Body, "待核实") || len(b.Flush(s.now, true)) != 0 {
		t.Fatal(next)
	}
}
