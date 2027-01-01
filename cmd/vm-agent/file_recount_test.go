package main

import (
	"crypto/sha256"
	"fmt"
	"testing"

	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmagent"
)

// The fixture reserves 2 MiB outside the station folder. Only the remaining
// MiB is available to published files. Reopening must not consume it twice.
func TestDesktopRecountStatus(t *testing.T) {
	d, peer := localDesktop(t)
	t.Cleanup(d.jobs.Close)
	d.initial.UsedMB, d.initial.LimitMB = 2, 3
	check := func(want int64) {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- d.publishLocked("off") }()
		m, err := proto.ReadMsg(peer)
		var st proto.StationStatus
		if err != nil || m.ID != 0 || m.T != "station.status" || m.Decode(&st) != nil {
			t.Fatal(err, m)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if st.UsedMB != want || st.LimitMB != 3 || d.initial.UsedMB != 2 {
			t.Errorf("used=%d want=%d limit=%d initial=%d", st.UsedMB, want, st.LimitMB, d.initial.UsedMB)
		}
	}
	for phase := 0; phase < 3; phase++ {
		func() {
			a, err := vmagent.OpenFileArea(d.projects, 1<<20)
			if err != nil {
				t.Fatal(err)
			}
			defer a.Close()
			d.area = a
			f, err := vmagent.OpenFolderService(a)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			var id uint64
			ask := func(kind string, body any, wantErr string) {
				t.Helper()
				id++
				req, err := proto.NewMsg(kind, id, body)
				if err != nil {
					t.Fatal(err)
				}
				m, err := f.Handle(t.Context(), req)
				if err != nil || m.ID != id {
					t.Fatal(err, m)
				}
				if wantErr == "" && m.T == "reply" {
					return
				}
				var b proto.ErrorBody
				if wantErr == "" || m.T != "error" || m.Decode(&b) != nil || b.Code != wantErr {
					t.Fatalf("phase=%d %s got %s %s want error=%q", phase, kind, m.T, m.Body, wantErr)
				}
			}
			put := func(name string, b []byte, wantErr string) {
				t.Helper()
				ask("put", proto.PutReq{Path: "素材/组/" + name, Size: int64(len(b)), Data: b, Sha256: fmt.Sprintf("%x", sha256.Sum256(b))}, wantErr)
			}
			switch phase {
			case 0:
				check(2)
				for i := 0; i < 4; i++ {
					put(fmt.Sprint(i), make([]byte, 256<<10), "")
				}
				check(3)
			case 1:
				check(3)
				check(3)
				put("extra", []byte("x"), "quota")
				check(3)
				ask("rm", station.PathReq{Path: "素材/组", Recursive: true}, "")
				check(2)
			case 2:
				check(2)
			}
		}()
	}
}
