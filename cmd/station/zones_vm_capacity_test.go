package main

import (
	"testing"
	"time"

	"wscompute/proto"
	"wscompute/station"
)

// Read the actual station announcement via the gate. Changes notifications
// are coalesced, so wait for the stable value, not a particular event count.
func awaitQueue(t *testing.T, s *localSlot, count, jobs, memory int, vm string) {
	t.Helper()
	until := time.Now().Add(4 * time.Second)
	for {
		st := s.gateway.LocalStatus()
		w := st.Workload
		if st.VMState == vm && st.Queue == count && w != nil && len(w.Running) == 0 && w.MaxJobs == jobs && w.MemoryMB == memory {
			return
		}
		if time.Now().After(until) {
			t.Fatalf("want %d queued, %d slots, %d MB, %s; got %+v, %+v", count, jobs, memory, vm, st, w)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestGuestCapacityRelease(t *testing.T) {
	for _, test := range []string{"stop", "raise", "overcommit", "drop-native", "pause", "server-task", "server-none"} {
		t.Run(test, func(t *testing.T) {
			ctx, s := localFileGuest(t)
			cfg := station.Settings{Tiers: []string{"task", "native"}, MaxJobs: 3, MemoryMB: 1536, CPUPercent: 40}
			set := func() {
				t.Helper()
				if err := s.applyPreferences(cfg); err != nil {
					t.Fatal(err)
				}
			}
			set()
			requireVMFile(t, ctx, s, "ensure", "", nil, "running")
			requireVMFile(t, ctx, s, "ensure", "", nil, "running")
			if e := s.configure(ctx, proto.WorkspaceRegion{Timezone: "UTC", Locale: "C.UTF-8"}); e != nil {
				t.Fatal(e)
			}
			launch := func() string {
				t.Helper()
				got, err := s.launch(ctx, "自检", nil)
				if err != nil || got.State != "queued" || got.ID == "" {
					t.Fatal("expected queued task", got, err)
				}
				return got.ID
			}
			first, second := launch(), launch()
			awaitQueue(t, s, 2, 3, 1536, "running")
			if got, e := s.cancel(ctx, second); e != nil || got.State != "cancelled" {
				t.Fatal("queued cancellation", got, e)
			}
			awaitQueue(t, s, 1, 3, 1536, "running")
			wantVM, want := "off", "done"
			switch test {
			case "stop":
				requireVMFile(t, ctx, s, "stop", "", nil, "off")
			case "raise":
				cfg.MemoryMB = 2045
				set()
				awaitQueue(t, s, 1, 3, 2045, "running")
				cfg.MemoryMB++
				set()
				wantVM = "running"
			case "overcommit":
				cfg.MemoryMB = 1024
				set()
				if st := s.gateway.LocalStatus(); st.VMState != "off" {
					t.Fatal("owner acknowledged an overcommitted guest", st)
				}
				if _, err := s.vmFiles(ctx, "ensure", "", nil); err == nil {
					t.Fatal("guest started below minimum")
				}
			case "drop-native":
				cfg.Tiers = []string{"task"}
				set()
			case "server-task", "server-none":
				tiers := []string{"task"}
				if test == "server-none" {
					tiers, want = nil, "cancelled"
				}
				if err := s.gateway.SetLocalVMFileTiers(tiers); err != nil {
					t.Fatal(err)
				}
				if s.gateway.LocalStatus().VMState != "off" {
					t.Fatal("revocation left the guest running")
				}
				if _, err := s.vmFiles(ctx, "stop", "", nil); err == nil {
					t.Fatal("a revoked client could still request shutdown")
				}
				if err := s.gateway.SetLocalVMFileTiers([]string{"task", "native"}); err != nil {
					t.Fatal(err)
				}
			case "pause":
				cfg.Paused = true
				set()
				cfg.Paused = false
				set()
				want = "cancelled"
			}
			awaitQueue(t, s, 0, 3, cfg.MemoryMB, wantVM)
			for _, item := range []struct{ id, want string }{{first, want}, {second, "cancelled"}} {
				got, err := s.wait(ctx, item.id)
				if err != nil || got.ID != item.id || got.State != item.want {
					t.Fatal("unexpected receipt", item, got, err)
				}
			}
			rows, err := s.list(ctx)
			if err != nil || len(rows) != 2 || rows[0].ID != second || rows[1].ID != first {
				t.Fatal("lost or replayed job", rows, err)
			}
		})
	}
}
