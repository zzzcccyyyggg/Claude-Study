package orca

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestRestoreSentLedger(t *testing.T) {
	now := time.Unix(1700000000, 0)
	f := FileMeta{Name: "日报.txt", Size: 5, ModifiedNS: now.UnixNano()}
	var old OutputPoller
	if r := old.Poll(now, []FileMeta{f}, ""); !r.Baseline {
		t.Fatal(r)
	}
	version := f
	version.ModifiedNS++
	if e := old.Remember(version, []byte("first")); e != nil {
		t.Fatal(e)
	}
	records := old.Ledger()
	if len(records) != 2 || records[0].SHA256 != "" || len(records[1].SHA256) != 64 {
		t.Fatal(records)
	}
	var fresh OutputPoller
	if fresh.RestoreLedger(records) != nil || !reflect.DeepEqual(records, fresh.Ledger()) || fresh.RestoreLedger(nil) == nil {
		t.Fatal("not a one-time initialization")
	}
	records[1].SHA256 = ""
	test := func(body, action string) {
		version.ModifiedNS++
		now = now.Add(10 * time.Second)
		if r := fresh.Poll(now, []FileMeta{version}, ""); r.Baseline || len(r.Ready) != 0 {
			t.Fatal(r)
		}
		now = now.Add(10 * time.Second)
		if r := fresh.Poll(now, []FileMeta{version}, ""); len(r.Ready) != 1 {
			t.Fatal(r)
		}
		v, e := fresh.Finish(version, []byte(body), "")
		if e != nil || v.Action != action {
			t.Fatal(v, e)
		}
	}
	test("first", "duplicate")
	test("later", "new")
}

func TestOutputLedgerRejectsPartialRecords(t *testing.T) {
	valid := SentOutput{FileMeta: FileMeta{Name: "a.txt", Size: 1, ModifiedNS: 1}}
	for _, v := range []SentOutput{
		{FileMeta: valid.FileMeta, SHA256: "0"},
		{FileMeta: valid.FileMeta, SHA256: strings.Repeat("aZ", 32)},
		{FileMeta: FileMeta{Name: "../a.txt", Size: 1}},
		{FileMeta: FileMeta{Name: "a.txt", ModifiedNS: -1}},
	} {
		var p OutputPoller
		if p.RestoreLedger([]SentOutput{valid, v}) == nil || len(p.Ledger()) != 0 || p.RestoreLedger(nil) != nil {
			t.Fatal(v)
		}
	}
}
