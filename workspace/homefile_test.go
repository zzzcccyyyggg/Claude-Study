package workspace

import (
	"bytes"
	"encoding/json"
	"strings"
	"sync"
	"testing"
)

func TestHomeSample(t *testing.T) {
	for _, name := range []string{"ws01", "ws08", "ab", "example_1"} {
		if !ValidHomeName(name) {
			t.Fatal(name)
		}
	}
	for _, name := range []string{"ws00", "ws09", "ws01f", "ws1", "root", "X", "user.a", "user/name", ".."} {
		if ValidHomeName(name) {
			t.Fatal(name)
		}
	}
	parts := []string{"data", "small.txt"}
	for _, tc := range []struct {
		sample   HomeSample
		expected error
	}{
		{HomeSample{Missing: true}, ErrHomeMissing},
		{HomeSample{Linked: true}, ErrHomeUnreadable},
		{HomeSample{Unreadable: true}, ErrHomeUnreadable},
		{HomeSample{NonRegular: true}, ErrHomeNotOurs},
		{HomeSample{WrongOwner: true}, ErrHomeNotOurs},
		{HomeSample{Data: []byte("long")}, ErrHomeNotOurs},
		{HomeSample{Data: []byte("abc")}, nil},
	} {
		data, err := ReadHomeSample("ws01", parts, tc.sample, 3)
		if err != tc.expected || err != nil && len(data) > 0 {
			t.Fatal(err)
		}
	}
	for _, bad := range [][]string{nil, {}, {"."}, {".."}, {"data", "../file"}, {"data", "x\\y"}, {"data", "a:b"}, {"data", strings.Repeat("x", 65)}} {
		if _, err := ReadHomeSample("ws01", bad, HomeSample{}, 3); err != ErrInvalid {
			t.Fatal(bad, err)
		}
	}
}

func TestHomeBridgeStatus(t *testing.T) {
	m := New()
	w, err := m.Create(CreateRequest{})
	if err != nil {
		t.Fatal(err)
	}
	c, err := m.Create(CreateRequest{Role: Comm, Target: w.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.WXBridgeStatus(w.ID, nil, 0); err != ErrDenied {
		t.Fatal(err)
	}
	if missing, err := m.WXBridgeStatus(c.ID, nil, 0); err != nil || missing.State != "absent" || missing.ID != c.ID {
		t.Fatal(missing, err)
	}
	for _, raw := range [][]byte{{}, {255}, []byte("null"), []byte("[]"), []byte("{"), make([]byte, BridgeStatusLimit+1)} {
		if got := ParseBridgeStatus(raw, 100); got.State != "unknown" || got.Age != nil || got.Why != nil {
			t.Fatal(got)
		}
	}
	doc := []byte(`{"state":"paused","why":"no-peers","updatedAt":102,"contacts":0,"groups":16,"contactsBad":true,"manual":false,"note":"ignored"}`)
	got := ParseBridgeStatus(doc, 100)
	encoded, _ := json.Marshal(got)
	if string(encoded) != `{"state":"paused","why":"no-peers","age":0,"contacts":0,"groups":16,"contactsBad":true,"manual":false}` {
		t.Fatal(string(encoded))
	}
	padded := append(bytes.Clone(doc), bytes.Repeat([]byte(" "), BridgeStatusLimit-len(doc))...)
	if ParseBridgeStatus(padded, 102).State != "paused" || ParseBridgeStatus(append(padded, ' '), 102).State != "unknown" {
		t.Fatal("size boundary")
	}
	bad := ParseBridgeStatus([]byte(`{"state":"x","why":"private","updatedAt":true,"contacts":false,"groups":17,"contactsBad":1,"manual":0}`), 99)
	if bad.State != "unknown" || bad.Why != nil || bad.Age != nil || bad.Contacts != nil || bad.Groups != nil || bad.Manual != nil || bad.ContactsBad {
		t.Fatal(bad)
	}
	if m.PanelBridgeStatus(c.ID, doc, 100) != nil {
		t.Fatal("stopped card exposed")
	}
	if m.Start(c.ID) != nil {
		t.Fatal("start")
	}
	card := m.PanelBridgeStatus(c.ID, doc, 1000000102)
	if card == nil || card.ID != "" || card.Age != nil {
		t.Fatal(card)
	}
	if card = m.PanelBridgeStatus(c.ID, doc, 1000000101); card == nil || card.Age == nil || *card.Age != 999999999 {
		t.Fatal(card)
	}
}

func TestHomeWritesAndGeneration(t *testing.T) {
	m := New()
	w, err := m.Create(CreateRequest{})
	if err != nil {
		t.Fatal(err)
	}
	c, err := m.Create(CreateRequest{Role: Comm, Target: w.ID})
	if err != nil {
		t.Fatal(err)
	}
	h := NewHomeFiles(m)
	parts := []string{"data", "item.txt"}
	content := []byte("abc")
	rev, err := h.Write(w.ID, parts, 0, content)
	if err != nil || rev == 0 {
		t.Fatal(err)
	}
	content[0] = 'x'
	if _, err = h.Write(w.ID, parts, 0, nil); err != ErrHomeConflict {
		t.Fatal(err)
	}
	if _, err = h.Write(w.ID, append(parts, "extra"), 0, nil); err != ErrHomeConflict {
		t.Fatal(err)
	}
	if _, err = h.Read(c.ID, parts, 100); err != ErrHomeMissing {
		t.Fatal(err)
	}
	if _, err = h.Read(w.ID, parts, 2); err != ErrHomeNotOurs {
		t.Fatal(err)
	}
	f, err := h.Read(w.ID, parts, 3)
	if err != nil || string(f.Data) != "abc" {
		t.Fatal(f, err)
	}
	f.Data[1] = 'x'
	if next, _ := h.Read(w.ID, parts, 3); string(next.Data) != "abc" {
		t.Fatal("shared backing array")
	}
	var group sync.WaitGroup
	attempts := make(chan error, 8)
	for range cap(attempts) {
		group.Go(func() { _, err := h.Write(w.ID, parts, rev, []byte("next")); attempts <- err })
	}
	group.Wait()
	close(attempts)
	committed := 0
	for a := range attempts {
		if a == nil {
			committed++
		} else if a != ErrHomeConflict {
			t.Fatal(a)
		}
	}
	if committed != 1 {
		t.Fatal(committed)
	}
	state := []string{".wxbridge", "status.json"}
	if _, err = h.Write(w.ID, state, 0, nil); err != ErrDenied {
		t.Fatal(err)
	}
	if _, err = h.Write(c.ID, state, 0, []byte(`{"state":"running","updatedAt":1}`)); err != nil {
		t.Fatal(err)
	}
	if got, err := h.WXBridgeStatus(c.ID, 5); err != nil || got.Age == nil || *got.Age != 4 || got.State != "running" {
		t.Fatal(got, err)
	}
	if m.Destroy(w.ID, false) != nil {
		t.Fatal("destroy")
	}
	fresh, err := m.Create(CreateRequest{})
	if err != nil || fresh.ID != w.ID {
		t.Fatal(fresh, err)
	}
	if _, err = h.Read(fresh.ID, parts, 100); err != ErrHomeMissing {
		t.Fatal(err)
	}
	if _, err = h.Write(fresh.ID, parts, rev, nil); err != ErrHomeConflict {
		t.Fatal(err)
	}
	if _, err = h.Write(fresh.ID, []string{"outside", "file"}, 0, nil); err != ErrDenied {
		t.Fatal(err)
	}
}
