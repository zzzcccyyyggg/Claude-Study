package workspace

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestLocalePatchSyntax(t *testing.T) {
	edge := `{"timezone":"America/Argentina/Buenos_Aires","screen":"3840x2160","locale":"en_US.UTF-8"}`
	full := edge + strings.Repeat(" ", 512-len(edge))
	for _, body := range []string{`{}`, `{"screen":"800x600"}`, `{"timezone":"Etc/GMT+8"}`, full} {
		if !ValidateLocaleJSON([]byte(body)) {
			t.Errorf("rejected %q", body)
		}
	}
	for _, body := range []string{
		"", "null", "[]", "{} {}", "{\"locale\":\"\xff\"}", full + " ",
		`{"screen":"800x0600"}`, `{"screen":"799x600"}`, `{"screen":"800x2161"}`,
		`{"locale":"zh_cn.UTF-8"}`, `{"locale":"en_US.UTF-8\n"}`, `{"locale":"en","loc\u0061le":"fr"}`,
		`{"timezone":"../zone"}`, `{"timezone":"zone1970"}`, `{"timezone":"A/B/C/D"}`,
		`{"locale":null}`, `{"timezone":false}`, `{"screen":800}`, `{"other":1}`,
	} {
		if ValidateLocaleJSON([]byte(body)) {
			t.Errorf("accepted %q", body)
		}
	}
}

func TestLocaleEnvironmentAndRollback(t *testing.T) {
	m := New()
	u, err := m.Create(CreateRequest{})
	if err != nil {
		t.Fatal(err)
	}
	initial, e := m.LocaleStatus(u.ID)
	if e != nil || initial.Identity.Configured || initial.Identity.Screen != "1600x900" || initial.Identity.Locale != "C.UTF-8" || initial.Identity.Timezone != "America/Los_Angeles" {
		t.Fatal(initial, e)
	}
	o := LocaleObservation{Locales: []string{"  zh_CN.utf8  "}, Timezones: []string{"Asia/Shanghai"}}
	changed, e := m.SetLocaleJSON(u.ID, []byte(`{"locale":"zh_CN.UTF-8","timezone":"Asia/Shanghai"}`), o)
	if e != nil || !changed.Identity.Configured {
		t.Fatal(changed, e)
	}
	// A resolution-only change must not re-probe the existing locale.
	changed, e = m.SetLocaleJSON(u.ID, []byte(`{"screen":"1280x720"}`), LocaleObservation{ProbeFailed: true, Timezones: []string{}})
	if e != nil || changed.Identity.Screen != "1280x720" {
		t.Fatal(changed, e)
	}
	view, e := m.DesktopLocale(u.ID, DesktopObservation{})
	if e != nil || view.Environment != DisplayMarker+"\nTZ=Asia/Shanghai\nLANG=zh_CN.UTF-8\nLANGUAGE=zh_CN:zh\nWS_SCREEN=1280x720\n" ||
		view.Region != (LocaleRegion{"Asia/Shanghai", "zh_CN.UTF-8"}) {
		t.Fatal(view, e)
	}
	for _, fault := range []LocaleObservation{{WriteFailed: true}, {CommitFailed: true}} {
		for _, clear := range []bool{false, true} {
			if clear {
				_, e = m.ClearLocale(u.ID, fault)
			} else {
				_, e = m.SetLocaleJSON(u.ID, []byte(`{"locale":"en_US.UTF-8","timezone":"UTC"}`), fault)
			}
			if !errors.Is(e, ErrLocaleIO) {
				t.Fatalf("clear %t, got %v", clear, e)
			}
			now, e := m.LocaleStatus(u.ID)
			if e != nil || now != changed {
				t.Fatal(now, e)
			}
			current, e := m.DesktopLocale(u.ID, DesktopObservation{})
			if e != nil || !reflect.DeepEqual(view, current) {
				t.Fatal(current, e)
			}
		}
	}
	cleared, e := m.ClearLocale(u.ID)
	if e != nil || cleared != initial {
		t.Fatal(cleared, e)
	}
	v, e := m.DesktopLocale(u.ID, DesktopObservation{})
	if e != nil || v.Environment != "" || v.Region.Locale != "C.UTF-8" {
		t.Fatal(v, e)
	}
}

func TestLocaleAvailabilityAndState(t *testing.T) {
	m := New()
	if _, e := m.SetLocaleJSON("ws01", []byte("{}")); e != ErrNotFound {
		t.Fatal(e)
	}
	if _, e := m.SetLocaleJSON("ws01", []byte("null")); e != ErrInvalid {
		t.Fatal(e)
	}
	u, e := m.Allocate(CreateRequest{})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = m.ClearLocale(u.ID); e != ErrState {
		t.Fatal(e)
	}
	if e = m.Provision(u.ID); e != nil {
		t.Fatal(e)
	}
	if e = m.Start(u.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = m.SetLocaleJSON(u.ID, []byte("{}")); e != ErrState {
		t.Fatal(e)
	}
	if e = m.Fail(u.ID); e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		body string
		o    LocaleObservation
		want error
	}{
		{`{"locale":"en_US.UTF-8"}`, LocaleObservation{Locales: []string{"EN_US.utf8"}}, ErrInvalid},
		{`{"locale":"en_US.UTF-8"}`, LocaleObservation{ProbeFailed: true}, ErrLocaleIO},
		{`{"timezone":"UTC","locale":"fr"}`, LocaleObservation{Timezones: []string{}, ProbeFailed: true}, ErrInvalid},
		{`{"timezone":"Example/Unknown"}`, LocaleObservation{}, ErrInvalid},
		{`{"locale":"C.UTF-8"}`, LocaleObservation{ProbeFailed: true}, nil},
	} {
		if _, err := m.SetLocaleJSON(u.ID, []byte(tc.body), tc.o); err != tc.want {
			t.Errorf("%s: %v", tc.body, err)
		}
	}
	if r, _ := m.Get(u.ID); r.State != "failed" {
		t.Fatal(r.State)
	}
	d, e := m.DesktopLocale(u.ID, DesktopObservation{})
	if e != nil || d.Environment == "" || strings.Contains(d.Environment, "LANGUAGE=") {
		t.Fatal(d, e)
	}
	if e = m.Destroy(u.ID, false); e != nil {
		t.Fatal(e)
	}
	replacement, e := m.Create(CreateRequest{})
	if e != nil || replacement.ID != u.ID {
		t.Fatal(replacement, e)
	}
	if s, e := m.LocaleStatus(replacement.ID); e != nil || s.Identity.Configured {
		t.Fatal(s, e)
	}
}

func TestLocaleDesktopPreview(t *testing.T) {
	if DesktopScreen("1920x1080") != "1920x1080" || DesktopScreen("3841x2160") != "1600x900" {
		t.Fatal("unexpected screen")
	}
	m := New()
	u, e := m.Create(CreateRequest{})
	if e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 8; i++ {
		o := DesktopObservation{TranslationRegular: i&1 != 0, HasZH: i&2 != 0, HasZHCN: i&4 != 0,
			Packages: "xfonts-base\t1\tii \nfonts-noto-cjk\t1\trc \nfonts-liberation\t3\tii"}
		d, e := m.DesktopLocale(u.ID, o)
		if e != nil || d.UseTranslation != (i == 3) || d.Resizable || d.Depth != 24 || !slices.Equal(d.MissingFonts, []string{"fonts-noto-cjk"}) {
			t.Fatal(i, d, e)
		}
		text, e := RenderDesktopLanguage(DisplayMarker+"\nNOVNCLOCALE", o)
		if e != nil || strings.Contains(text, "NOVNCLOCALE") || strings.Contains(text, "zh_CN") != d.UseTranslation || !strings.HasSuffix(text, "\n") {
			t.Fatal(text, e)
		}
	}
	for _, tpl := range []string{"NOVNCLOCALE", DisplayMarker + "\nWSHOME", strings.Repeat("\n", 5) + DisplayMarker, DisplayMarker + "\x00"} {
		if text, e := RenderDesktopLanguage(tpl, DesktopObservation{}); e != ErrInvalid || text != "" {
			t.Fatal(text, e)
		}
	}
}
