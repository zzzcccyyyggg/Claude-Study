package workspace

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestManagedReadsAndReplacement(t *testing.T) {
	initial := []byte("示例\n" + ManagedMarker + "\n")
	m, e := NewManagedFiles([]ManagedEntry{
		{Kind: "file", Name: "sample", Owner: 42, Group: 7, Data: initial, Mode: 0600},
		{Kind: "file", Name: "unmarked", Data: []byte("user note")},
		{Kind: "file", Name: "bad", Unreadable: true, Data: initial},
		{Kind: "link", Name: "link"},
		{Kind: "dir", Name: "folder"},
	})
	if e != nil {
		t.Fatal(e)
	}
	n := len(initial)
	clear(initial)
	if !m.IsManaged("sample") {
		t.Fatal("input aliases the stored bytes")
	}
	if s, ok := m.ReadText("sample", 2); !ok || s != "�" {
		t.Fatalf("cut character %q", s)
	}
	if s, ok := m.ReadText("sample", -1); !ok || s != "" {
		t.Fatal("negative limit")
	}
	if _, e = m.ReadOwned("sample", 41, n); e != ErrDenied {
		t.Fatal(e)
	}
	if _, e = m.ReadOwned("sample", 42, n-1); e != ErrDenied {
		t.Fatal(e)
	}
	b, e := m.ReadOwned("sample", 42, n)
	if e != nil || len(b) != n {
		t.Fatal(e)
	}
	clear(b)
	if !m.IsManaged("sample") {
		t.Fatal("returned bytes changed source")
	}
	for _, name := range []string{"bad", "unmarked", "link", "folder"} {
		if m.IsManaged(name) || m.WriteManaged(name, ManagedWrite{}) != ErrUnitConflict || m.RemoveManaged(name) != ErrUnitConflict {
			t.Fatal(name)
		}
	}
	old, _ := m.Entry("sample")
	text := ManagedMarker + "\n# new\n"
	for _, q := range []ManagedWrite{{Text: text, StageFailed: true}, {Text: text, ReplaceFailed: true}} {
		if e = m.WriteManaged("sample", q); e != ErrManagedIO {
			t.Fatal(e)
		}
		if row, _ := m.Entry("sample"); !reflect.DeepEqual(row, old) {
			t.Fatal("lost original")
		}
	}
	if e = m.WriteManaged("sample", ManagedWrite{Text: text, Mode: 0640, SyncFailed: true}); e != ErrManagedSync {
		t.Fatal(e)
	}
	row, ok := m.Entry("sample")
	if !ok || row.Mode != 0640 || row.Owner != 0 || row.Group != 0 || string(row.Data) != text {
		t.Fatal(row)
	}
	if m.RemoveManaged("sample") != nil || m.RemoveManaged("sample") != nil {
		t.Fatal("deletion not idempotent")
	}
	if _, e = m.ReadOwned("sample", 0, 100); !errors.Is(e, ErrNotFound) {
		t.Fatal(e)
	}
}

func TestManagedNamesMarkerAndLimits(t *testing.T) {
	for _, name := range []string{"", ".", "..", "../parent", "/other", "a//b", "a/b/c", "a/..", "a\\b", "c:file", "a\x00b"} {
		if _, e := NewManagedFiles([]ManagedEntry{{Name: name, Kind: "file"}}); e != ErrInvalid {
			t.Fatalf("accepted name %q", name)
		}
	}
	for _, kind := range []string{"link", "file", "unknown"} {
		if _, e := NewManagedFiles([]ManagedEntry{{Name: "a", Kind: kind}, {Name: "a/sub", Kind: "file"}}); e != ErrInvalid {
			t.Fatal(kind, e)
		}
	}
	for _, v := range []struct {
		head string
		want bool
	}{
		{ManagedMarker, true}, {strings.Repeat("\r\n", 4) + " " + ManagedMarker + " ", true},
		{"prefix " + ManagedMarker, false}, {ManagedMarker + " suffix", false},
		{strings.Repeat("\u2028", 5) + ManagedMarker, false},
	} {
		m, e := NewManagedFiles([]ManagedEntry{{Name: "entry", Kind: "file", Data: []byte(v.head)}})
		if e != nil || m.IsManaged("entry") != v.want {
			t.Fatalf("%q %v", v.head, e)
		}
	}
	huge := strings.Repeat(" ", ManagedReadLimit) + ManagedMarker
	m, e := NewManagedFiles([]ManagedEntry{{Name: "huge", Kind: "file", Data: []byte(huge)}})
	if e != nil {
		t.Fatal(e)
	}
	got, _ := m.ReadText("huge", ManagedReadLimit+100)
	if len(got) != ManagedReadLimit || m.IsManaged("huge") {
		t.Fatal("marker outside read window")
	}
}

func TestManagedPreviewAndDisplay(t *testing.T) {
	fixture := ManagedPreview{ID: "ws02", Port: 6769, Label: "guest_2", CPUs: 3, MemoryMB: 3073,
		Desktop: DesktopObservation{TranslationRegular: true, HasZH: true}}
	text, e := RenderManagedPreview(ManagedMarker+"\n# wsNN WSUSER WSHOME\n# CPUQUOTA MEMHIGH MEMMAX MEMFILES TASKSMAX\n# NOVNCLOCALE", fixture)
	if e != nil || text != ManagedMarker+"\n# ws02 guest_2 home-guest_2\n# 300% 2560M 3073M 768M 1536\n# # noVNC language: zh_CN\n" {
		t.Fatal(text, e)
	}
	m, _ := NewManagedFiles(nil)
	if e = m.WriteManaged("note", ManagedWrite{Text: text, Mode: 0600}); e != nil || !m.IsManaged("note") {
		t.Fatal(e)
	}
	for _, tpl := range []string{"# no marker", ManagedMarker + "\n#!", ManagedMarker + "\nnot a comment", ManagedMarker + "\n# OPENTCP", strings.Repeat("\n", 5) + ManagedMarker} {
		if text, e := RenderManagedPreview(tpl, fixture); e != ErrInvalid || text != "" {
			t.Fatalf("accepted %q", tpl)
		}
	}
	if _, e := RenderDesktopLanguage(ManagedMarker+"\n# CPUQUOTA", fixture.Desktop); e != ErrInvalid {
		t.Fatal("unresolved desktop token")
	}
	if _, e := RenderDesktopLanguage("\x1f"+ManagedMarker+"\nNOVNCLOCALE", fixture.Desktop); e != ErrInvalid {
		t.Fatal("desktop marker must be a separate line")
	}
	if _, e := RenderManagedPreview(ManagedMarker+"\n# WSHOME", ManagedPreview{ID: "ws01", Port: 6768}); e != ErrInvalid {
		t.Fatal("implicit label")
	}
}

func TestManagedProcessAndResidue(t *testing.T) {
	for _, tc := range []struct {
		q    ProcessObservation
		want ProcessResult
	}{
		{ProcessObservation{Stdout: "a\r\nb", Stderr: "c\r"}, ProcessResult{0, "a\nb", "c\n"}},
		{ProcessObservation{Stream: true, ReturnCode: 3, Stdout: "ignored"}, ProcessResult{ReturnCode: 3}},
		{ProcessObservation{TimedOut: true, Stderr: "ignored"}, ProcessResult{ReturnCode: 124}},
		{ProcessObservation{StartFailed: true}, ProcessResult{ReturnCode: 127}},
	} {
		if got := tc.q.Result(); got != tc.want || got.OK() != (tc.want.ReturnCode == 0) {
			t.Fatal(got)
		}
	}
	marked := []byte(ManagedMarker)
	rows := []ManagedEntry{
		{Name: "ws01.service", Kind: "file", Data: marked}, {Name: "ws01f", Kind: "file", Data: marked},
		{Name: "ws02.service", Kind: "file", Data: marked}, {Name: "ws01.custom", Kind: "file"},
		{Name: "ws01.d", Kind: "dir"}, {Name: "ws01.d/a", Kind: "file", Data: marked}, {Name: "ws01.d/b", Kind: "file"},
		{Name: "group.wants", Kind: "dir"}, {Name: "group.wants/ws01.timer", Kind: "link"},
		{Name: "group.wants/ws01.file", Kind: "file", Data: marked},
	}
	m, e := NewManagedFiles(rows)
	if e != nil {
		t.Fatal(e)
	}
	q := ResidueObservation{KeepHome: true, HomePresent: true, FilesHomePresent: true,
		Objects: map[string]bool{"desktop": true}, Accounts: map[string]ProcessObservation{"owner": {}, "files": {}, "proxy": {TimedOut: true}}}
	report, e := m.ReviewResidue("ws01", q)
	if e != nil || !slices.Equal(report.Cleared, []string{"group.wants/ws01.timer", "ws01.d/a", "ws01.service"}) ||
		!slices.Equal(report.Conflicts, []string{"ws01.custom", "ws01.d"}) ||
		!slices.Equal(report.Remaining, []string{"unit:ws01.custom", "unit:ws01.d", "object:desktop", "home:files", "account:files"}) {
		t.Fatal(report, e)
	}
	if !m.IsManaged("ws01.service") {
		t.Fatal("preview mutated input")
	}
	if _, e = m.ReviewResidue("ws01", ResidueObservation{Accounts: map[string]ProcessObservation{"other": {}}}); e != ErrInvalid {
		t.Fatal(e)
	}
}
