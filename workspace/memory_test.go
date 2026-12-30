package workspace

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestResourceParserBoundaries(t *testing.T) {
	for _, raw := range []string{"\x1c", "\x1d", "\x1e", "\x1f", strings.Repeat(" ", 513)} {
		r, err := New().AllocateJSON([]byte(raw))
		if err != nil || r.CPUs != 2 || r.MemoryMB != 3072 {
			t.Fatal(r, err)
		}
		if len(raw) == 1 {
			s := MemorySample{"1" + raw, raw + "max", "full avg10=0.00 avg60=0.00 avg300=0.00 "}
			if v := s.Reading("ws01"); v == nil || v.UsedMB != 0 || v.HighMB != nil {
				t.Fatal(v)
			}
		}
	}
	for _, digits := range []string{"１０２４", "１０2٤", "𝟙𝟘𝟚𝟜"} {
		if v := measuredMB("MemTotal: "+digits+" kB", "MemTotal"); v == nil || *v != 1 {
			t.Fatal(digits, v)
		}
	}
	if n := measuredMB("MemTotal: +1024 kB", "MemTotal"); n != nil {
		t.Fatal(*n)
	}
}

func TestMemorySampleLimits(t *testing.T) {
	const full = "full avg10=111.00 avg60=71.09 avg300=100.00 "
	s := MemorySample{" 99999999999999999999\n", "1048575", "some ignored\n" + full + "total=42\n"}
	v := s.Reading("ws08")
	if v == nil || v.UsedMB != 95367431640624 || v.HighMB == nil || *v.HighMB != 0 || v.FullAvg60 != 71.09 || v.FullAvg300 != 100 {
		t.Fatal(v)
	}
	s.High = "max"
	s.Current = "0" + strings.Repeat(" ", 63) + "discarded"
	s.Pressure = strings.Repeat("x", 511-len(full)) + "\n" + full
	if v = s.Reading("ws01"); v == nil || v.HighMB != nil || v.UsedMB != 0 {
		t.Fatal(v)
	}
	s.Pressure = "x" + s.Pressure
	if s.Reading("ws01") != nil {
		t.Fatal("read past pressure sample")
	}
	for _, bad := range []MemorySample{
		{"1", "max", "some" + full}, {"1", "max", strings.TrimSpace(full)}, {"1", "max", strings.Replace(full, "100.00", "100.01", 1)},
		{"-1", "0", full}, {"1", "MAX", full}, {"1", strings.Repeat("1", 21), full}, {"0", "1", strings.Replace(full, "71.09", "71.9", 1)},
	} {
		if bad.Reading("ws01") != nil {
			t.Fatal(bad)
		}
	}
	if (MemorySample{"0", "0", full}).Reading("ws09") != nil {
		t.Fatal("unknown workspace")
	}
}

func TestResourceStatusFollowsStoredState(t *testing.T) {
	m := New()
	w, err := m.Create(CreateRequest{})
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte(`{"current":"3145729","high":"max","pressure":"full avg10=0.00 avg60=1.00 avg300=2.00 total=1"}`)
	assert := func(want bool) {
		t.Helper()
		v, e := m.ResourceStatus(w.ID, raw)
		if e != nil || (v.MemoryNow != nil) != want || want && v.MemoryNow.UsedMB != 3 {
			t.Fatal(v, e)
		}
	}
	assert(false)
	if m.Start(w.ID) != nil {
		t.Fatal("start")
	}
	assert(true)
	if _, err = m.Observe(w.ID, Observation{}); err != nil {
		t.Fatal(err)
	}
	assert(true)
	for _, bad := range []string{`{}`, `{"current":1}`, `{"path":"none"}`, `{"current":"1","current":"0"}`, strings.Repeat(" ", 8193)} {
		if _, err = m.ResourceStatus(w.ID, []byte(bad)); err != ErrInvalid {
			t.Fatal(bad, err)
		}
	}
	if v, e := m.ResourceStatus(w.ID, []byte(`{"current":"0"}`)); e != nil || v.MemoryNow != nil {
		t.Fatal(v, e)
	}
	if m.Fail(w.ID) != nil {
		t.Fatal("fail")
	}
	if _, err = m.Observe(w.ID, Observation{ServiceRunning: true}); err != nil {
		t.Fatal(err)
	}
	assert(false)
}

func TestResizeObservedRollbackAndPriority(t *testing.T) {
	unit := ResourceUnit{Present: true, Managed: true}
	broken := ResourceUnit{Present: true, Managed: true, WriteFailed: true}
	unmanaged := ResourceUnit{Present: true}
	for _, tc := range []struct {
		stage       string
		code        int
		state, body string
		units       ResizeUnits
	}{
		{"状态", 7, "missing", "{}", ResizeUnits{}},
		{"状态", 3, "running", "{}", ResizeUnits{}},
		{"参数校验", 2, "stopped", `{"cpus":1000000001,"memoryMB":1}`, ResizeUnits{}},
		{"资源检查", 3, "stopped", `{"cpus":8,"memoryMB":1023}`, ResizeUnits{}},
		{"修改资源", 3, "stopped", `{"cpus":2,"memoryMB":3072}`, ResizeUnits{}},
		{"单元文件冲突", 6, "stopped", "", ResizeUnits{Service: unit, Slice: unmanaged, Files: broken}},
		{"修改资源", 6, "stopped", "", ResizeUnits{Service: unit, Files: broken}},
		{"修改资源", 6, "stopped", "", ResizeUnits{Service: unit, ReloadFailed: true}},
		{"修改资源", 6, "stopped", "", ResizeUnits{Service: unit, Files: unit, CommitFailed: true}},
		{"", 0, "failed", `{"cpus":2,"memoryMB":3072}`, ResizeUnits{Service: unit}},
	} {
		m := New()
		id := "ws01"
		if tc.state != "missing" {
			if _, err := m.Create(CreateRequest{}); err != nil {
				t.Fatal(err)
			}
			if tc.state == "running" && m.Start(id) != nil || tc.state == "failed" && m.Fail(id) != nil {
				t.Fatal(tc)
			}
		}
		before, _ := m.Get(id)
		if tc.body == "" {
			tc.body = `{"cpus":3,"memoryMB":4097}`
		}
		res, after, err := m.ResizeObserved(id, []byte(tc.body), tc.units)
		rec, _ := m.Get(id)
		if !reflect.DeepEqual(before, rec) {
			t.Fatal(tc, rec)
		}
		if tc.code == 0 {
			if err != nil || res.ID != id || after.Service.Quota.MemoryHighMB != 2560 {
				t.Fatal(tc, res, after, err)
			}
			continue
		}
		var se *SetupError
		if !errors.As(err, &se) || se.Code != tc.code || se.Step != tc.stage || after != tc.units {
			t.Fatal(tc, se, after)
		}
		encoded, _ := json.Marshal(se)
		if strings.Contains(string(encoded), "memoryMB") {
			t.Fatal("echoed submitted values")
		}
	}
}
