package workspace

import (
	"reflect"
	"strings"
	"testing"
)

func TestHostFeatureText(t *testing.T) {
	text := "# comment\nOTHER=1\n\t COMM \t= group,\x1cprivate\r\n COMPUTE= native , task, script\nCOMPUTE_STATIONS\t=\u30002\x1f"
	want := HostFeatures{
		Comm:        CommFeatures{Comm: true, Private: true, Group: true, Valid: true},
		Compute:     ComputeFeatures{Enabled: true, Tiers: []string{"task", "script", "native"}, Valid: true},
		MaxStations: 2,
	}
	f := ParseHostFeatures(text)
	if !reflect.DeepEqual(f, want) || ParseCommFeatures(text) != f.Comm ||
		!reflect.DeepEqual(ParseComputeFeatures(text), f.Compute) || ParseComputeStations(text) != 2 {
		t.Fatal(f)
	}
	if got := string(f.LimitsText()); got != "COMM=private,group\nCOMPUTE=task,script,native\nCOMPUTE_STATIONS=2\n" ||
		!reflect.DeepEqual(ParseHostFeatures(got), want) {
		t.Fatal(got)
	}
	f.Compute.Tiers[0] = "other"
	if !reflect.DeepEqual(ParseHostFeatures(text), want) {
		t.Fatal("tier list shared between parses")
	}
}

func TestHostFeatureSettingsAreIndependent(t *testing.T) {
	for _, tc := range []struct {
		text, comm, compute string
		commOK, computeOK   bool
		max                 int
	}{
		{"", "private,group", "off", true, true, 3},
		{"COMM=off\nCOMPUTE=off\nCOMPUTE_STATIONS=3", "off", "off", true, true, 3},
		{"COMM=private\nCOMM=private\nCOMPUTE=task,native", "off", "task,native", false, true, 3},
		{"COMM=group\nCOMPUTE=task\nCOMPUTE=off\nCOMPUTE_STATIONS=2", "group", "off", true, false, 2},
		{"COMM=private,private\nCOMPUTE=task,task\nCOMPUTE_STATIONS=2\nCOMPUTE_STATIONS=2", "off", "off", false, false, 1},
		{"COMM=\nCOMPUTE=script,native\nCOMPUTE_STATIONS=02", "off", "off", false, false, 1},
		{"COMM=private\nCOMPUTE=native,task,script,\nCOMPUTE_STATIONS=２", "private", "off", true, false, 1},
		{"COMM=private # note\nCOMPUTE=SCRIPT,task\nCOMPUTE_STATIONS=+2", "off", "off", false, false, 1},
		{"\u3000COMM=off\nCOMPUTE\u00a0=task\nX=1\rCOMPUTE_STATIONS=1", "private,group", "off", true, true, 3},
		{"COMM=off\rCOMPUTE=task\nCOMPUTE_STATIONS=0", "off", "off", false, true, 1},
		{"COMM=group,private\nCOMPUTE= script , task\nCOMPUTE_STATIONS=4", "private,group", "task,script", true, true, 1},
	} {
		f := ParseHostFeatures(tc.text)
		if f.Comm.Value() != tc.comm || f.Compute.Value() != tc.compute || f.Comm.Valid != tc.commOK ||
			f.Compute.Valid != tc.computeOK || f.MaxStations != tc.max || f.Compute.Tiers == nil {
			t.Fatalf("%q: %+v", tc.text, f)
		}
	}
}

func TestHostFeatureDescriptions(t *testing.T) {
	for _, tc := range []struct{ text, comm, compute string }{
		{"", "通讯区里装了私聊、群聊", "这台服务器安装时没有选本地算力站"},
		{"COMM=off\nCOMPUTE=task", "这台服务器安装时没有选通讯区", "本地算力站最多开到：固定任务"},
		{"COMM=group\nCOMPUTE=native,task,script", "通讯区里装了群聊", "本地算力站最多开到：固定任务、受控程序、原生运行"},
		{"COMM=\nCOMPUTE=script", "limits.conf 里的 COMM 写得不对，通讯区先按没装处理", "limits.conf 里的 COMPUTE 写得不对，本地算力站先按没装处理"},
	} {
		f := ParseHostFeatures(tc.text)
		desc, err := f.Compute.Describe()
		if err != nil || desc != tc.compute || f.Comm.Describe() != tc.comm {
			t.Fatal(f.Comm.Describe(), desc, err)
		}
	}
	// Reverse projection normalizes order and removes duplicates. Human
	// descriptions preserve the order of the supplied list.
	c := ComputeFeatures{Enabled: true, Valid: true, Tiers: []string{"native", "task", "task"}}
	if d, err := c.Describe(); c.Value() != "task,native" || err != nil || d != "本地算力站最多开到：原生运行、固定任务、固定任务" {
		t.Fatal(c, d, err)
	}
	c.Tiers = []string{"other"}
	if _, err := c.Describe(); err != ErrInvalid || c.Value() != "" {
		t.Fatal(c, err)
	}
}

func TestHostFeatureReads(t *testing.T) {
	base := "COMM=group\nCOMPUTE=task\nCOMPUTE_STATIONS=2"
	full := strings.Repeat("#", ManagedReadLimit-len(base)-1) + "\n" + base
	for _, tc := range []struct {
		kind, data, visible string
		unreadable          bool
	}{
		{"", "", "", false},
		{"dir", "", "", false},
		{"file", base, "", true},
		{"file", base, base, false},
		{"file", "\xff" + base, "�" + base, false},
		{"file", full + "\nCOMM=off", base, false},
		{"file", "#" + full, strings.TrimSuffix(base, "2"), false},
	} {
		var entries []ManagedEntry
		if tc.kind != "" {
			entries = []ManagedEntry{{Name: "limits.conf", Kind: tc.kind, Data: []byte(tc.data), Unreadable: tc.unreadable}}
		}
		fs, err := NewManagedFiles(entries)
		if err != nil {
			t.Fatal(err)
		}
		want := ParseHostFeatures(tc.visible)
		if got := ReadHostFeatures(fs); !reflect.DeepEqual(got, want) || ReadCommFeatures(fs) != want.Comm ||
			!reflect.DeepEqual(ReadComputeFeatures(fs), want.Compute) || ReadComputeStations(fs) != want.MaxStations {
			t.Fatal(got, want)
		}
	}
	if !reflect.DeepEqual(ReadHostFeatures(nil), ParseHostFeatures("")) {
		t.Fatal("nil reader changed the missing file defaults")
	}
}

func TestHostFeatureImportBoundary(t *testing.T) {
	m := New()
	before := string(m.NativeLimits())
	for _, tc := range []struct {
		input string
		err   error
	}{
		{"COMPUTE=native,task", ErrDenied},
		{"COMPUTE=script\nCOMPUTE=off", ErrDenied},
		{"COMPUTE=task,native\nOTHER=1", ErrInvalid},
		{"COMM=off\nUNRELATED=1", ErrInvalid},
		{"COMM=private\x00", ErrInvalid},
		{"#\xff", ErrInvalid},
		{strings.Repeat(" ", 4097), ErrInvalid},
	} {
		if _, err := m.LoadHostProfile([]byte(tc.input)); err != tc.err || string(m.NativeLimits()) != before {
			t.Fatal(tc.err, err)
		}
	}
	const old = "COMM=\x1cprivate\nCOMPUTE=task\x1e\nCOMPUTE_STATIONS=\x1d2"
	stored, err := ParseHostProfile([]byte(old))
	if err != nil || stored.CommValid || stored.ComputeValid || stored.MaxStations != 1 {
		t.Fatal(stored, err)
	}
	if f := ParseHostFeatures(old); !f.Comm.Private || !f.Compute.Enabled || f.MaxStations != 2 {
		t.Fatal(f)
	}
}
