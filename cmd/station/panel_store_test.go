package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wscompute/wxbridge"
)

func TestPanelStoreCommitFailureAndReopen(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "session")
	open := func() (*localPanel, func()) {
		t.Helper()
		s, e := wxbridge.OpenStore(dir)
		if e != nil {
			t.Fatal(e)
		}
		z, e := loadStoredHost(t.Context(), s, s.Created(), true)
		if e != nil {
			s.Close()
			t.Fatal(e)
		}
		z.store = s
		return &localPanel{z: z, host: panelFixtureHost}, func() { z.close(); s.Close() }
	}
	p, closeFirst := open()
	defer func() {
		if closeFirst != nil {
			closeFirst()
		}
	}()
	page := panelRecord(t, p, panelFixtureRequest(t, "GET", "/", ""), 200).Body.String()
	if !strings.Contains(page, "本机保存") || strings.Contains(page, "退出程序后清空") {
		t.Fatal("wrong persistence label")
	}
	if other, e := wxbridge.OpenStore(dir); e == nil {
		other.Close()
		t.Fatal("concurrent access")
	}
	panelJSON(t, p, panelFixtureRequest(t, "POST", panelCollectionPath, `{"name":"测试工作区"}`), 202, "", nil)
	n := len(p.z.history.Events)
	if n == 0 {
		t.Fatal("missing creation")
	}
	panelJSON(t, p, panelFixtureRequest(t, "GET", panelCollectionPath, ""), 200, "", nil)
	panelJSON(t, p, panelFixtureRequest(t, "POST", panelEventPath, `{"op":"message","message":{"id":"m1","side":"L","title":"主控","text":"password=example"}}`), 422, "STORE_INPUT", nil)
	if len(p.z.history.Events) != n {
		t.Fatal("read or rejected operation added history")
	}
	// Invalidate the store shape only after the first transaction commits.
	extra := filepath.Join(dir, "unexpected")
	if e := os.WriteFile(extra, []byte("test"), 0600); e != nil {
		t.Fatal(e)
	}
	panelJSON(t, p, panelFixtureRequest(t, "POST", panelCollectionPath, `{"name":"未提交"}`), 503, "STORE_FAILED", nil)
	if e := os.Remove(extra); e != nil {
		t.Fatal(e)
	}
	panelJSON(t, p, panelFixtureRequest(t, "GET", panelCollectionPath, ""), 503, "STORE_FAILED", nil)
	closeFirst()
	closeFirst = nil
	after, closeAfter := open()
	defer closeAfter()
	var items []struct{ Name string }
	panelJSON(t, after, panelFixtureRequest(t, "GET", panelCollectionPath, ""), 200, "", &items)
	if len(items) != 1 || items[0].Name != "测试工作区" || len(after.z.history.Events) != n {
		t.Fatal("did not restore just the committed transaction")
	}
}
