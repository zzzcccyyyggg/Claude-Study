package workspace

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func runObservedFileLink(t *testing.T, m *Manager, id, op, opts string, code int) FileLinkResult {
	t.Helper()
	raw := []byte(`{"observe":true` + opts + "}")
	r, err := m.RunFileLink(id, op, raw, true)
	if (err == nil) != (code == 0) || err != nil && (err.Code != code || r.Data != nil || r.Reassert) || err == nil && (r.Data["id"] != id || r.Reassert != (op != "key")) {
		t.Fatalf("%s %s %s: %+v %+v", id, op, opts, r, err)
	}
	return r
}

func TestFileLinkPartialAddRollback(t *testing.T) {
	m := New()
	w := create(t, m, CreateRequest{})
	c := pair(t, m, w, "私聊")
	r := runObservedFileLink(t, m, c.ID, "add", `,"rules":{"failAdd":[{"comm":"ws02","target":"ws01","channel":"filelink","kind":"est-back"}]}`, 6)
	if r.Changed || len(r.Reconciled) != 2 || r.Reconciled[0].Added != 5 || r.Reconciled[1].Removed != 2 || !r.Reconciled[1].OK || m.FileLinkInvolved(w.ID) {
		t.Fatal(r)
	}
	r = runObservedFileLink(t, m, c.ID, "add", "", 0)
	if !r.Changed || r.Data["keyed"] != false || r.Data["egress"] != true || r.Data["rules"] != 3 || r.Reconciled[0].Added != 3 {
		t.Fatal(r)
	}
	runObservedFileLink(t, m, c.ID, "key", "", 0)
	r = runObservedFileLink(t, m, c.ID, "add", `,"rules":{"missingTable":true}`, 6)
	if r.Changed || len(r.Reconciled) != 1 {
		t.Fatal(r)
	}
	must(t, m.AuthorizeFiles(c.ID, w.ID))
	r = runObservedFileLink(t, m, c.ID, "add", "", 0)
	if r.Changed || r.Data["keyed"] != true || r.Reconciled[0].Added != 0 {
		t.Fatal(r)
	}
}

func TestFileLinkRegistrationAndRotation(t *testing.T) {
	m := New()
	w := create(t, m, CreateRequest{})
	c := pair(t, m, w, "甲")
	runObservedFileLink(t, m, c.ID, "add", "", 0)
	r := runObservedFileLink(t, m, c.ID, "key", "", 0)
	if !r.Changed || r.Data["fingerprint"] != "offline" {
		t.Fatal(r)
	}
	for _, tc := range []struct {
		fault string
		code  int
		lost  bool
	}{
		{"stopped", 3, false}, {"noHost", 3, false}, {"generate", 6, false}, {"register", 3, false},
		{"conflict", 6, true}, {"reload", 6, true}, {"rejected", 6, true}, {"delivery", 6, true},
	} {
		r = runObservedFileLink(t, m, c.ID, "key", `,"fault":"`+tc.fault+`"`, tc.code)
		after, _ := m.Get(c.ID)
		summary, e := m.FilesInfo(w.ID)
		must(t, e)
		_, e = m.NativeState()
		if !after.Xfer.Keyed || !after.Xfer.Enabled || r.Changed != tc.lost || (e != nil) != tc.lost ||
			(len(summary.Files.Keys) == 0) != tc.lost || m.StoredFileGrant(c.ID, w.ID) == tc.lost ||
			(m.AuthorizeFiles(c.ID, w.ID) != nil) != tc.lost {
			t.Fatalf("%s %+v %+v %v", tc.fault, r, after, e)
		}
		must(t, m.Authorize(c.ID, w.ID))
		runObservedFileLink(t, m, c.ID, "add", "", 0)
		if (m.AuthorizeFiles(c.ID, w.ID) != nil) != tc.lost {
			t.Fatal("re-add changed registration")
		}
		runObservedFileLink(t, m, c.ID, "key", "", 0)
		must(t, m.AuthorizeFiles(c.ID, w.ID))
	}
	seed, e := m.NativeState()
	must(t, e)
	restored, e := LoadNativeState(seed)
	must(t, e)
	must(t, restored.AuthorizeFiles(c.ID, w.ID))
}

func TestFileLinkCleanupOrder(t *testing.T) {
	m := New()
	w := create(t, m, CreateRequest{})
	c := pair(t, m, w, "甲")
	must(t, m.EnableFileLink(c.ID))
	must(t, m.SetFileLink(c.ID, Xfer{Enabled: true, Keyed: true}))
	must(t, m.Stop(w.ID))
	r, err := m.RunFileLink(c.ID, "remove", []byte(`{"observe":true,"fault":"cleanup","rules":{"current":[{"channel":"filelink","comm":"ws02","target":"ws01","kind":"new","unremovable":true}]}}`), false)
	if !r.Changed || err == nil || err.Message != "规则已经撤掉，但目标上的钥匙没有删干净" || r.Reconciled[0].OK || m.StoredFileGrant(c.ID, w.ID) {
		t.Fatal(r, err)
	}
	must(t, m.Start(w.ID))
	if m.AuthorizeFiles(c.ID, w.ID) == nil {
		t.Fatal("cleanup restored access")
	}
	if _, e := m.NativeState(); e == nil {
		t.Fatal("exported an unrepresented grant")
	}
	info, e := m.FilesInfo(w.ID)
	must(t, e)
	if len(info.Files.Keys) != 1 {
		t.Fatal(info)
	}
	r = runObservedFileLink(t, m, c.ID, "remove", `,"rules":{"missingTable":true}`, 0)
	if !r.Changed || r.Data["keyRemoved"] != 1 || r.Reconciled[0].OK {
		t.Fatal(r)
	}
	r = runObservedFileLink(t, m, c.ID, "remove", `,"rules":{"unreadable":true}`, 0)
	if r.Changed || r.Data["keyRemoved"] != 0 || r.Reconciled[0].Table != nil {
		t.Fatal(r)
	}
	_, e = m.NativeState()
	must(t, e)
	must(t, m.Authorize(c.ID, w.ID))
}

func TestFileLinkRegistrationLimit(t *testing.T) {
	m := New()
	w := create(t, m, CreateRequest{})
	c := pair(t, m, w, "甲")
	for i := 1; i <= 5; i++ {
		_, e := m.FileGrantChange(w.ID, false, []byte(fmt.Sprintf(`{"fixture":%d}`, i)))
		must(t, e)
	}
	runObservedFileLink(t, m, c.ID, "add", "", 0)
	runObservedFileLink(t, m, c.ID, "key", "", 3)
	_, e := m.FileGrantChange(w.ID, true, []byte(`{"fixture":1}`))
	must(t, e)
	for range 2 {
		runObservedFileLink(t, m, c.ID, "key", "", 0)
	}
	runObservedFileLink(t, m, c.ID, "remove", `,"fault":"cleanup"`, 6)
	if _, e = m.FileGrantChange(w.ID, false, []byte(`{"fixture":1}`)); e == nil {
		t.Fatal("ignored leftover registration")
	}
	runObservedFileLink(t, m, c.ID, "remove", "", 0)
	info, e := m.FilesInfo(w.ID)
	must(t, e)
	if len(info.Files.Keys) != 4 {
		t.Fatal(info)
	}
}

func TestFileLinkInvalidObservation(t *testing.T) {
	m := New()
	w := create(t, m, CreateRequest{})
	c := pair(t, m, w, "甲")
	runObservedFileLink(t, m, c.ID, "add", "", 0)
	runObservedFileLink(t, m, c.ID, "key", "", 0)
	before := m.List()
	for _, v := range []string{`{}`, `null`, `{"observe":true,"observe":false}`, `{"observe":true,"target":"ws03"}`, `{"observe":true,"fault":null}`, `{"observe":true,"fault":"baseline"}`, `{"observe":true,"rules":{"current":[{}]}}`, `{"observe":true,"rules":{},"fault":"reconcile"}`, strings.Repeat(" ", 66<<10) + `{"observe":true}`} {
		r, err := m.RunFileLink(c.ID, "remove", []byte(v), false)
		if err == nil || err.Code != 2 || r.Changed || !reflect.DeepEqual(m.List(), before) {
			t.Fatal("invalid observation accepted")
		}
		must(t, m.AuthorizeFiles(c.ID, w.ID))
	}
	runObservedFileLink(t, m, "ws08", "remove", "", 7)
	runObservedFileLink(t, m, w.ID, "add", "", 3)
	runObservedFileLink(t, m, c.ID, "key", `,"rules":{}`, 2)
	runObservedFileLink(t, m, c.ID, "other", "", 2)
}
