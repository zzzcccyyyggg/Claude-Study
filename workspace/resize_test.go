package workspace

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestResizeJSON(t *testing.T) {
	m := NewWithLimits(Limits{CPUs: 4, MemoryMB: 8192, ReservedMB: 1024})
	w, err := m.Allocate(CreateRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.SetResourcesJSON("missing", nil); err != ErrNotFound {
		t.Fatal(err)
	}
	if _, err := m.SetResourcesJSON(w.ID, nil); err != ErrState {
		t.Fatal(err)
	}
	if err = m.Provision(w.ID); err != nil {
		t.Fatal(err)
	}
	const body = `{"cpus":4,"memoryMB":7168}`
	raw := body + strings.Repeat(" ", 512-len(body))
	history := m.History(w.ID)
	for _, bad := range []string{
		"", "{}", "[]", raw + " ", body + body, `{"cpus":1}`, `{"memoryMB":1024}`,
		`{"CPUs":1,"memoryMB":1024}`, `{"cpus":1,"cpus":2,"memoryMB":1024}`,
		`{"cpus":1,"memoryMB":1024,"other":0}`, `{"cpus":true,"memoryMB":1024}`,
		`{"cpus":1.0,"memoryMB":1024}`, `{"cpus":"2","memoryMB":1024}`,
		`{"cpus":2,"memoryMB":null}`, `{"cpus":0,"memoryMB":1024}`, `{"cpus":1,"memoryMB":1023}`,
		`{"cpus":5,"memoryMB":1024}`, `{"cpus":2,"memoryMB":7169}`,
	} {
		if _, err := m.SetResourcesJSON(w.ID, []byte(bad)); err != ErrInvalid {
			t.Fatalf("%q: %v", bad, err)
		}
	}
	got, _ := m.Get(w.ID)
	if got.CPUs != w.CPUs || got.MemoryMB != w.MemoryMB {
		t.Fatal(got)
	}
	r, err := m.SetResourcesJSON(w.ID, []byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(r)
	if err != nil || string(encoded) != `{"id":"`+w.ID+`","cpus":4,"memoryMB":7168}` {
		t.Fatal(string(encoded), err)
	}
	if _, err := m.SetResources(w.ID, 4, 7168); err != ErrState {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(m.History(w.ID), history) {
		t.Fatal("resize changed lifecycle")
	}
	if m.Start(w.ID) != nil {
		t.Fatal("start")
	}
	if _, err := m.SetResources(w.ID, 1, 1024); err != ErrState {
		t.Fatal(err)
	}
	if m.Fail(w.ID) != nil {
		t.Fatal("fail")
	}
	if _, err := m.SetResources(w.ID, 4, 7168); err != nil {
		t.Fatal(err)
	}
	if got, _ := m.Get(w.ID); got.State != "failed" {
		t.Fatal(got)
	}
	if m.Destroy(w.ID, true) != nil {
		t.Fatal("destroy")
	}
	if _, err := m.SetResources(w.ID, 1, 1024); err != ErrState {
		t.Fatal(err)
	}
}

func TestResizeUnitTransaction(t *testing.T) {
	m := New()
	w, err := m.Create(CreateRequest{})
	if err != nil {
		t.Fatal(err)
	}
	unit := ResourceUnit{Present: true, Managed: true}
	for _, fail := range []string{"conflict", "write", "reload", "commit", "empty reload"} {
		before := ResizeUnits{Service: unit, Slice: unit, Files: unit}
		want := ErrResizeFailed
		switch fail {
		case "conflict":
			before.Slice.Managed = false
			want = ErrUnitConflict
		case "write":
			before.Files.WriteFailed = true
		case "reload":
			before.ReloadFailed = true
		case "commit":
			before.CommitFailed = true
		case "empty reload":
			before = ResizeUnits{ReloadFailed: true}
		}
		after, err := m.ResizeWithUnits(w.ID, 3, 4097, before)
		if err != want || before != after {
			t.Fatalf("%s: %+v %v", fail, after, err)
		}
		if got, _ := m.Get(w.ID); !reflect.DeepEqual(got, w) {
			t.Fatalf("partial commit: %+v", got)
		}
	}
	core := UnitQuota{CPUPercent: 300, MemoryMaxMB: 4097, MemoryHighMB: 3414, TasksMax: 1536}
	matching := ResourceUnit{Present: true, Quota: core} // unmanaged but unchanged
	out, err := m.ResizeWithUnits(w.ID, 3, 4097, ResizeUnits{Service: matching, Slice: unit, Files: unit})
	if err != nil || out.Slice.Quota != core || out.Service != matching || out.Files.Quota != (UnitQuota{MemoryMaxMB: 1024, TasksMax: 1536}) {
		t.Fatal(out, err)
	}
	out, err = m.ResizeWithUnits(w.ID, 1, 1024, ResizeUnits{Service: unit, Files: unit})
	if err != nil || out.Slice.Present || out.Files.Quota != (UnitQuota{MemoryMaxMB: 256, TasksMax: 1024}) || out.Service.Quota.MemoryHighMB != 853 {
		t.Fatal(out, err)
	}
}

func TestResizeDefersAdmissionUntilStart(t *testing.T) {
	m := NewWithLimits(Limits{MemoryMB: 8192, ReservedMB: 1024, AvailableMB: 3072})
	w, err := m.Create(CreateRequest{})
	if err != nil {
		t.Fatal(err)
	}
	other, err := m.Create(CreateRequest{})
	if err != nil {
		t.Fatal(err)
	}
	c, err := m.Create(CreateRequest{Role: Comm, Target: w.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err = m.Start(other.ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{w.ID, c.ID} {
		if _, err = m.SetResources(id, 2, 5120); err != nil {
			t.Fatal(err)
		}
		if err = m.Start(id); err != ErrCapacity {
			t.Fatal(err)
		}
		if _, err = m.SetResources(id, 2, 3072); err != nil {
			t.Fatal(err)
		}
		if err = m.Start(id); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := m.Get(c.ID); got.Target != w.ID || got.Link == nil {
		t.Fatal(got)
	}
}

func TestResizeSerializesWithStart(t *testing.T) {
	m := New()
	w, err := m.Create(CreateRequest{})
	if err != nil {
		t.Fatal(err)
	}
	// If start wins, a later resize cannot change the running record.
	// If resize wins, start must see the entire new CPU/memory pair.
	begin := make(chan struct{})
	resized, started := make(chan error, 1), make(chan error, 1)
	go func() {
		<-begin
		_, err := m.SetResources(w.ID, 4, 4096)
		resized <- err
	}()
	go func() {
		<-begin
		started <- m.Start(w.ID)
	}()
	close(begin)
	if err := <-started; err != nil {
		t.Fatal(err)
	}
	switch err := <-resized; err {
	case nil:
		w.CPUs, w.MemoryMB = 4, 4096
	case ErrState:
	default:
		t.Fatal(err)
	}
	if got, _ := m.Get(w.ID); got.State != "running" || got.CPUs != w.CPUs || got.MemoryMB != w.MemoryMB {
		t.Fatal(got)
	}
}

func TestResizePersistentBounds(t *testing.T) {
	const maxMB = 16 << 20
	m := NewWithLimits(Limits{CPUs: 2048, MemoryMB: 2 * maxMB})
	w, err := m.Create(CreateRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.SetResources(w.ID, 1025, maxMB); err != ErrInvalid {
		t.Fatal(err)
	}
	if _, err = m.SetResources(w.ID, 1024, maxMB+1); err != ErrInvalid {
		t.Fatal(err)
	}
	if _, err = m.SetResources(w.ID, 1024, maxMB); err != nil {
		t.Fatal(err)
	}
}
