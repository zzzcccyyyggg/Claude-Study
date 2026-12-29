package vmagent

import (
	"testing"
	"time"
	"wscompute/vmproto"
)

func TestInvalidSetupClearsGuestReady(t *testing.T) {
	g := testJobs(t).AttachGuest()
	defer g.Close()
	configure(t, g)
	old, ready := g.CurrentSetup()
	if !ready {
		t.Fatal("missing initial setup")
	}
	invalid := old
	invalid.TZ = "Nonexistent/Zone"
	guestCall(t, g, "setup", invalid, "bad_request")
	if current, ok := g.CurrentSetup(); ok || current != old {
		t.Fatal(current, ok)
	}
	guestCall(t, g, "disk.limit", vmproto.DiskLimit{GB: 30}, "setup_required")
	guestCall(t, g, "toolchain.pending", nil, "setup_required")
	configure(t, g)
	guestCall(t, g, "disk.limit", vmproto.DiskLimit{GB: 30}, "")
}
func TestGuestRestoreMarker(t *testing.T) {
	j := testJobs(t)
	g := j.AttachGuest()
	defer g.Close()
	configure(t, g)
	r, e := j.toolDir()
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	state := toolReceipts{Apt: aptState{Packages: []string{"jq"}}}
	if e = saveReceipts(r, state); e != nil {
		t.Fatal(e)
	}
	check := func(want bool) {
		t.Helper()
		if got := guestCall(t, g, "toolchain.pending", nil, "").(bool); got != want {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	check(true)
	if e = r.WriteFile(restoreMarker, []byte("ok"), 0600); e != nil {
		t.Fatal(e)
	}
	check(false)
	state.Apt.Removing = "jq"
	if e = saveReceipts(r, state); e != nil {
		t.Fatal(e)
	}
	check(true)
	if e = r.WriteFile(restoreMarker, []byte("retry"), 0600); e != nil {
		t.Fatal(e)
	}
	st, e := r.Stat(restoreMarker)
	if e != nil {
		t.Fatal(e)
	}
	at := st.ModTime().Add(time.Minute)
	if j.needsToolRestore(at.Add(-time.Nanosecond)) || !j.needsToolRestore(at) {
		t.Fatal("wrong retry deadline")
	}
	if e = r.WriteFile(offlineToolFile, []byte("broken"), 0600); e != nil {
		t.Fatal(e)
	}
	if j.needsToolRestore(st.ModTime()) || !j.needsToolRestore(at) {
		t.Fatal("corrupt state should respect retry")
	}
	guestCall(t, g, "toolchain.failures", nil, "internal")
}
