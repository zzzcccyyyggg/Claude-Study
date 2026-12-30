package wxbridge

import (
	"bytes"
	"testing"
	"time"

	"wscompute/orca"
)

// Use real scan and fetch decisions. A skip and an unchanged touch each
// occupy one sent.json row without producing a new outbound attachment.
func TestOutboundPolledLedger(t *testing.T) {
	for _, kind := range []string{"touch", "skip", "station"} {
		t.Run(kind, func(t *testing.T) {
			var p orca.OutputPoller
			o := NewOutbound(true)
			at := p.Poll(time.Unix(10, 0), nil, "").Next
			next := func(file Attachment, how string) {
				t.Helper()
				item := orca.FileMeta{Name: file.Name, Size: int64(len(file.Data)), ModifiedNS: at.UnixNano()}
				if start := p.Poll(at, []orca.FileMeta{item}, ""); len(start.Ready) != 0 || !start.Polled {
					t.Fatal(start)
				}
				r := p.Poll(at.Add(10*time.Second), []orca.FileMeta{item}, "")
				at = r.Next
				if len(r.Ready) != 1 || r.Ready[0] != item {
					t.Fatal(r)
				}
				if how == "skip" {
					if err := p.Skip(item); err != nil {
						t.Fatal(err)
					}
					return
				}
				result, err := p.Finish(item, file.Data, "")
				if err != nil || result.Action != how {
					t.Fatal(result, err)
				}
				if how == "new" {
					d := o.CheckPolled(at, "甲", file)
					if d.Status != "queued" || d.ID == "" {
						t.Fatal(d)
					}
					if _, ok := o.Take(at, "乙", d.ID); ok {
						t.Fatal("wrong recipient claimed polled output")
					}
					got, ok := o.Take(at, "甲", d.ID)
					if !ok || got.Name != file.Name || !bytes.Equal(got.Data, file.Data) {
						t.Fatal("missing verified bytes")
					}
					if _, ok = o.Take(at, "甲", d.ID); ok {
						t.Fatal("polled output was available twice")
					}
				}
			}

			first := Attachment{Name: "first.txt", Data: []byte("same bytes")}
			if kind == "station" {
				// A separate fixed task already delivered a file by this name.
				sent := o.Check(at, "甲", "auto", first)
				if _, ok := o.Take(at, "甲", sent.ID); !ok {
					t.Fatal(sent)
				}
			} else {
				next(first, "new")
				other := Attachment{Name: "next.txt", Data: []byte("same bytes")}
				for i := range 500 {
					switch {
					case kind == "skip":
						next(other, "skip")
					case i == 0:
						next(other, "new")
					default:
						next(other, "duplicate")
					}
				}
				rows := p.Ledger()
				if len(rows) != 500 || rows[0].Name != other.Name || rows[499].Name != other.Name {
					t.Fatal("incorrect directory FIFO")
				}
			}
			if old := o.Check(at, "甲", "auto", first); old.Reason != "duplicate" {
				t.Fatal("legacy or fixed-task deduplication changed", old)
			}
			next(first, "new")
			next(first, "duplicate")
			if d := o.Check(at, "甲", "mention", first); d.Reason != "duplicate" {
				t.Fatal("polled receipt missing from recent deliveries", d)
			}
		})
	}
}

func TestOutboundPolledGuards(t *testing.T) {
	o := NewOutbound(true)
	for _, tc := range []struct {
		peer, name, data, reason string
	}{
		{"", "ok.txt", "test", "invalid-peer"},
		{"甲", "dir/file.txt", "test", "name"},
		{"甲", "test.txt", "密码为合成测试值", "secret"},
		{"甲", "report.txt", "", "empty"},
	} {
		d := o.CheckPolled(epoch, tc.peer, Attachment{Name: tc.name, Data: []byte(tc.data)})
		if d.Reason != tc.reason || d.ID != "" {
			t.Fatal(tc.name, d)
		}
	}
	if d := o.CheckPolled(epoch, "甲", outputArchive(t, "zip")); d.Status != "offered" || d.Reason != "confirmation" {
		t.Fatal(d)
	}
	o.SetAutomatic(false)
	if d := o.CheckPolled(epoch, "甲", Attachment{Name: "test.txt", Data: []byte("ok")}); d.Status != "offered" || d.Reason != "manual" {
		t.Fatal(d)
	}
}
