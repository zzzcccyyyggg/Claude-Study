package main

import (
	"crypto/sha256"
	"fmt"
	"net"
	"testing"
	"time"

	"wscompute/gate"
	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmagent"
)

// Recreate both ends and the entire stack on the same explicit directory.
// The gate receives real station.status frames over a memory pipe.
func TestStationRecountStatus(t *testing.T) {
	base := t.TempDir()
	const name = "素材/样本"
	for phase := 0; phase < 3; phase++ {
		func() {
			d, err := vmagent.OpenDiskProjects(base)
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			area, err := vmagent.OpenFileArea(d, 4<<30)
			if err != nil {
				t.Fatal(err)
			}
			defer area.Close()
			f, err := vmagent.OpenFolderService(area)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			a, b := net.Pipe()
			done := make(chan error, 1)
			go func() { defer b.Close(); done <- serve(b, f, nil) }()
			p := gate.PolicyFile{Server: []string{"task"}, Set: []string{"task"}}
			r := gate.Replay{State: gate.Snapshot{Paired: true, Policy: p}}
			defer func() {
				r.Close()
				a.Close()
				select {
				case err := <-done:
					if err != nil {
						t.Error(err)
					}
				case <-time.After(3 * time.Second):
					t.Error("station did not stop")
				}
			}()
			if err := r.AttachLocal(a); err != nil {
				t.Fatal(err)
			}
			var id uint64
			ask := func(kind string, body, dst any) {
				t.Helper()
				id++
				m, err := r.Handle(packet(t, kind, id, body))
				if err != nil || m.ID != id || m.T != "reply" || m.Decode(dst) != nil {
					t.Fatalf("phase %d %s: %v %s", phase, kind, err, m.Body)
				}
			}
			check := func(wantBytes, wantMB int64) {
				t.Helper()
				var du station.DuReply
				ask("du", station.PathReq{}, &du)
				// Read the same PcStatus projection as status without scheduling
				// a concurrent RTT probe just as the session is torn down.
				st := r.LocalStatus()
				if du.Truncated || du.Bytes != wantBytes || !st.Online || st.LimitMB != 4096 || st.UsedMB != wantMB {
					t.Fatalf("phase %d du=%+v online=%v used=%d limit=%d want %d bytes, %d MiB", phase, du, st.Online, st.UsedMB, st.LimitMB, wantBytes, wantMB)
				}
			}
			switch phase {
			case 0:
				check(0, 0)
				b := []byte("abc")
				var put proto.PutReply
				ask("put", proto.PutReq{Path: name, Size: int64(len(b)), Sha256: fmt.Sprintf("%x", sha256.Sum256(b)), Data: b}, &put)
				if !put.Done {
					t.Fatal(put)
				}
				check(3, 1)
			case 1:
				check(3, 1)
				var rm station.RmReply
				ask("rm", station.PathReq{Path: name}, &rm)
				if rm.Removed != 1 {
					t.Fatal(rm)
				}
				check(0, 0)
			case 2:
				check(0, 0)
			}
		}()
	}
}
