package gate

import (
	"slices"
	"testing"
	"wscompute/station"
)

func TestLocalLiteralScriptOptIn(t *testing.T) {
	for _, test := range []struct {
		paired bool
		caps   []string
		want   bool
	}{
		{false, localPortCaps(), false},
		{true, []string{"workspace-region"}, false},
		{true, []string{"vm-files"}, false},
		{true, append(localPortCaps(), "vm-exec"), false},
		{true, localPortCaps(), true},
	} {
		initial := []string{"task", "native"}
		r := &Replay{State: Snapshot{Paired: test.paired, Caps: test.caps, Policy: PolicyFile{Set: initial, Server: initial}}}
		r.EnableLocalScripts()
		r.EnableLocalScripts()
		if r.localScripts != test.want || slices.Contains(r.State.Caps, station.LiteralScriptCap) != test.want || slices.Contains(r.State.Policy.Server, "script") != test.want || !slices.Equal(initial, r.State.Policy.Set) {
			t.Fatal(test, r.State)
		}
		if r.localScriptChannel() || r.SetLocalVMFileTiers([]string{"task", "script"}) == nil {
			t.Fatal("no paired station connected")
		}
	}
	// A capability string alone cannot upgrade a previously negotiated slot.
	r, _ := localPortReplay(t, append(localPortCaps(), station.LiteralScriptCap))
	r.EnableLocalScripts()
	if r.localScripts || r.localScriptChannel() || r.SetLocalVMFileTiers([]string{"task", "script"}) == nil {
		t.Fatal("late opt-in")
	}
}
