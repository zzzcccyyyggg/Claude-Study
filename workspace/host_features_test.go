package workspace

import "testing"

func TestHostProfileInstallation(t *testing.T) {
	for _, tc := range []struct {
		input, value  string
		comm, compute bool
	}{
		{"", "COMM=private,group\nCOMPUTE=off\nCOMPUTE_STATIONS=3\n", true, true},
		{"COMM=group, private\nCOMPUTE=task\nCOMPUTE_STATIONS=2", "COMM=private,group\nCOMPUTE=task\nCOMPUTE_STATIONS=2\n", true, true},
		{"COMM=private,private\nCOMPUTE=task\nCOMPUTE=off\nCOMPUTE_STATIONS=0", "COMM=off\nCOMPUTE=off\nCOMPUTE_STATIONS=1\n", false, false},
		{"COMM=off\nCOMPUTE=off\nCOMPUTE_STATIONS=2\nCOMPUTE_STATIONS=2", "COMM=off\nCOMPUTE=off\nCOMPUTE_STATIONS=1\n", true, true},
	} {
		p, e := ParseHostProfile([]byte(tc.input))
		if e != nil || string(p.LimitsText()) != tc.value || p.CommValid != tc.comm || p.ComputeValid != tc.compute {
			t.Fatalf("%q: %+v %v", tc.input, p, e)
		}
	}
}

func TestHostLowerLimitKeepsExistingPair(t *testing.T) {
	m := New()
	work, e := m.Allocate(CreateRequest{})
	if e != nil {
		t.Fatal(e)
	}
	if e = m.Provision(work.ID); e != nil {
		t.Fatal(e)
	}
	if e = m.Start(work.ID); e != nil {
		t.Fatal(e)
	}
	high := []Station{{Slot: 3, Online: true}}
	if e = m.SetStations(work.ID, "single", high); e != nil {
		t.Fatal(e)
	}
	if _, e = m.LoadHostProfile([]byte("COMPUTE_STATIONS=1\nCOMPUTE=task")); e != nil {
		t.Fatal(e)
	}
	if _, e = m.SelectStation(work.ID, 3); e != nil {
		t.Fatal(e)
	}
	view, e := m.ComputeStatus(work.ID)
	if e != nil || view.MaxStations != 1 || len(view.Stations) != 2 || view.Stations[1].Slot != 3 {
		t.Fatal(view, e)
	}
	if m.SetStations(work.ID, "single", append(high, Station{Slot: 2})) == nil {
		t.Fatal("added a slot over limit")
	}
	if e = m.SetStations(work.ID, "single", nil); e != nil {
		t.Fatal(e)
	}
	if m.SetStations(work.ID, "single", high) == nil {
		t.Fatal("re-paired excess station")
	}
	if _, e = m.LoadHostProfile([]byte("COMPUTE=off")); e != nil {
		t.Fatal(e)
	}
	if m.SetStations(work.ID, "single", []Station{{Slot: 1}}) == nil {
		t.Fatal("registered despite disabled profile")
	}
	if _, e = m.SetComputeTiers(work.ID, []byte(`{"tiers":["task"]}`)); e == nil {
		t.Fatal("granted task despite host setting")
	}
}
