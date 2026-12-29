package wxbridge

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestNativeOutfilesRetention(t *testing.T) {
	now := time.Unix(1700000000, 0)
	file := Attachment{Name: "记录.txt", Data: []byte("ok")}
	sum := sha256.Sum256(file.Data)
	hash := hex.EncodeToString(sum[:])
	sent := []NativeSent{{file.Name, 2, now.UnixNano() + 123, hash}, {"未读.txt", 2, now.UnixNano(), ""}}
	raw, e := EncodeNativeSent(sent)
	if e != nil || !strings.Contains(string(raw), `"sha256": null`) {
		t.Fatal(string(raw), e)
	}
	decoded, e := DecodeNativeSent(raw)
	if e != nil || !reflect.DeepEqual(decoded, sent) {
		t.Fatal(decoded, e)
	}
	got := []NativeGot{{file.Name, hash, now.Unix()}}
	raw, e = EncodeNativeGot(got)
	if e != nil {
		t.Fatal(e)
	}
	read, e := DecodeNativeGot(raw)
	if e != nil || !reflect.DeepEqual(read, got) {
		t.Fatal(read, e)
	}
	o := NewOutbound(true)
	if o.LoadNativeSent(decoded) != nil || o.LoadNativeGot("甲", read) != nil {
		t.Fatal("restore")
	}
	if r := o.Check(now, "乙", "auto", file); r.Reason != "duplicate" {
		t.Fatal(r)
	}
	if r := o.Check(now, "乙", "auto", Attachment{Name: "未读.txt", Data: file.Data}); r.Status != "queued" {
		t.Fatal(r)
	}
	if r := o.Check(now, "乙", "mention", file); r.Status != "queued" {
		t.Fatal(r)
	}
	if r := o.Check(now.Add(600*time.Second-1), "甲", "mention", file); r.Reason != "duplicate" {
		t.Fatal(r)
	}
	if r := o.Check(now.Add(600*time.Second), "甲", "mention", file); r.Status != "queued" {
		t.Fatal(r)
	}
	if rows := o.NativeGot("甲"); len(rows) != 2 || rows[0] != got[0] || rows[1].T != now.Unix()+600 {
		t.Fatal(rows)
	}
	if r := o.Check(now.Add(601*time.Second), "甲", "get", file); r.Status != "queued" {
		t.Fatal(r)
	}
	if o.LoadNativeGot("甲", append(got, NativeGot{})) == nil || len(o.NativeGot("甲")) != 3 {
		t.Fatal("partial got restore")
	}
	if o.LoadNativeSent(append(sent, NativeSent{})) == nil || o.Check(now, "甲", "auto", file).Reason != "duplicate" {
		t.Fatal("partial sent restore")
	}
	o.Revoke("甲")
	if len(o.NativeGot("甲")) != 0 || len(o.NativeGot("乙")) == 0 {
		t.Fatal("revocation crossed peers")
	}
	for len(sent) < 500 {
		sent = append(sent, sent[1])
	}
	if err := o.LoadNativeSent(sent); err != nil {
		t.Fatal(err)
	}
	o.Check(now, "乙", "auto", Attachment{Name: "new.txt", Data: file.Data})
	if r := o.Check(now, "乙", "auto", file); r.Status != "queued" {
		t.Fatal("metadata-only rows did not count toward 500")
	}
}

func TestNativeOutfilesStrictJSON(t *testing.T) {
	for _, raw := range []string{
		"null", "{}", "[] []", "[null]", `[{"name":"a.txt","size":1,"mtime_ns":1}]`,
		`[{"name":"a.txt","size":1,"mtime_ns":1,"sha256":""}]`,
		`[{"name":"a.txt","size":null,"mtime_ns":1,"sha256":null}]`,
		`[{"name":"a.txt","size":1,"mtime_ns":1e10,"sha256":null}]`,
		`[{"name":"a.txt","size":1,"mtime_ns":-1,"sha256":null}]`,
		`[{"name":"a.txt","size":1,"mtime_ns":1,"sha256":false}]`,
		`[{"name":"a.txt","name":"b.txt","size":1,"mtime_ns":1,"sha256":null}]`,
		`[{"name":"a.txt","Size":1,"mtime_ns":1,"sha256":null}]`,
	} {
		if _, err := DecodeNativeSent([]byte(raw)); err == nil {
			t.Fatal(raw)
		}
	}
	if _, e := EncodeNativeGot(make([]NativeGot, 101)); e == nil {
		t.Fatal("got cap")
	}
	if _, e := EncodeNativeSent(make([]NativeSent, 501)); e == nil {
		t.Fatal("sent cap")
	}
	good := NativeGot{"合法.txt", strings.Repeat("b", 64), 1700000000}
	for _, bad := range []NativeGot{{"../a.txt", good.SHA256, 0}, {good.Name, strings.Repeat("A", 64), 1}, {good.Name, "", 0}, {good.Name, good.SHA256, -1}, {good.Name, good.SHA256, 253402300800}} {
		if _, e := EncodeNativeGot([]NativeGot{bad}); e == nil {
			t.Fatal(bad)
		}
	}
	var journal FileJournal
	for k := 0; k < 34; k++ {
		journal.Record(time.Unix(int64(1000+k), 0), k%2 == 0, fmt.Sprintf("测试%d.txt", k), "sent")
	}
	raw, err := journal.NativeFiles()
	var check FileJournal
	if err != nil || check.LoadNativeFiles(raw) != nil || !reflect.DeepEqual(journal, check) || len(check.entries) != 30 {
		t.Fatal(err)
	}
	for _, invalid := range []string{`[{"t":1,"name":"a.txt","dir":"bad","status":"sent"}]`, `[{"t":1,"dir":"in","name":"a.txt","status":"bogus"}]`, `[{"t":null,"dir":"out","name":"a.txt","status":"failed"}]`, string(raw[:len(raw)-1]) + `,{"t":1,"dir":"out","name":"a.txt","status":"sent"}]`} {
		if check.LoadNativeFiles([]byte(invalid)) == nil || !reflect.DeepEqual(journal, check) {
			t.Fatal("partial files restore")
		}
	}
}
