package wxbridge

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"testing"
)

func TestBridgeNotifyLifecycle(t *testing.T) {
	f := NotifyFixture{Events: []NotifyCall{
		{Method: "GetCapabilities"}, {Method: "GetServerInformation"},
		{Method: "Notify", Replaces: 27, App: "sender-private", Summary: "header-private", Body: "text-private",
			Icon: "icon-private", Actions: []string{"action-private"}, Hints: map[string]json.RawMessage{"key-private": json.RawMessage("1")}, Timeout: 10},
		{Method: "CloseNotification", ID: 27}, {Method: "CloseNotification", ID: 999},
		{AtMS: 2, Body: "[2条]"}, {AtMS: 4, Replaces: 27, Body: "[3 MESSAGES]"},
		{AtMS: 5, Body: "其他"}, {AtMS: 500, Body: "内容一"}, {AtMS: 501, Body: "内容二"},
		{AtMS: 3999, Body: "内容一"}, {AtMS: 4000, Body: "内容二"},
	}}
	samples := []string{"text-private", "内容一", "内容二"}
	for _, bus := range []string{"primary", "already", ""} {
		f.Bus = bus
		r, err := DiagnoseNotifications(f, samples)
		if err != nil || r.State != "complete" || r.EndMS != 4000 || r.Checks != 8 || !r.Released || !r.Removed ||
			r.Expected != 6 || r.Received != 7 || r.Complete != 4 || r.Merged != 2 || r.Logged != 7 || r.Callbacks != 7 ||
			!slices.Equal(r.IDs, []uint32{27, 2, 27, 4, 5, 6, 7}) || !slices.Equal(r.Closed, []uint32{27, 999}) {
			t.Fatal(r, err)
		}
		if r.Name != "org.freedesktop.Notifications" || r.Path != "/org/freedesktop/Notifications" ||
			!slices.Equal(r.Capabilities, []string{"body"}) || !slices.Equal(r.Information, []string{"wxbridge-diag", "wxbridge", "0.1", "1.2"}) {
			t.Fatal(r)
		}
		b, err := json.Marshal(r)
		if err != nil || bytes.Contains(b, []byte("private")) || bytes.Contains(b, []byte("内容")) {
			t.Fatal("unexpected notification content")
		}
		var legacy []NotifyEvent
		for _, e := range f.Events {
			if e.Method == "" || e.Method == "Notify" {
				legacy = append(legacy, NotifyEvent{AtMS: e.AtMS, Replaces: e.Replaces, Body: e.Body})
			}
		}
		want, err := SummarizeNotifications(legacy, samples)
		if err != nil || !reflect.DeepEqual(r.NotifyReport, want) {
			t.Fatal("diagnostic compatibility", err, r.NotifyReport, want)
		}
	}
}

func TestBridgeNotifyTimeout(t *testing.T) {
	for _, tc := range []struct {
		sixth, seconds, end, checks int
		state                       string
	}{
		{0, 0, 3500, 7, "complete"}, {499, 0, 3500, 7, "complete"}, {500, 0, 3500, 7, "complete"}, {501, 0, 4000, 8, "complete"},
		{501, 4, 4000, 7, "timeout"}, {176500, 180, 179500, 359, "complete"}, {176501, 0, 180000, 359, "timeout"},
	} {
		events := make([]NotifyCall, 6)
		events[5].AtMS = tc.sixth
		events = append(events, NotifyCall{AtMS: tc.end - 1}, NotifyCall{AtMS: tc.end, Method: "CloseNotification", ID: 7})
		r, err := DiagnoseNotifications(NotifyFixture{Seconds: tc.seconds, Events: events}, nil)
		if err != nil || r.State != tc.state || r.Received != 7 || r.EndMS != tc.end || r.Checks != tc.checks || len(r.Closed) != 0 {
			t.Fatal(tc, r, err)
		}
	}
	r, err := DiagnoseNotifications(NotifyFixture{}, nil)
	if err != nil || r.EndMS != 180000 || !r.Released || r.Received != 0 || r.State != "timeout" {
		t.Fatal(r, err)
	}
}

func TestBridgeNotifyInterruptedAndPassive(t *testing.T) {
	f := NotifyFixture{Events: []NotifyCall{{Replaces: 4294967295}, {}, {}, {}, {}, {}, {AtMS: 2000, Method: "interrupt"}, {AtMS: 2000}}}
	r, err := DiagnoseNotifications(f, nil)
	if err != nil || r.State != "interrupted" || r.EndMS != 2000 || r.Checks != 3 || r.Callbacks != 6 || r.Logged != 6 ||
		!r.Removed || !r.Released || r.IDs[0] != 4294967295 {
		t.Fatal(r, err)
	}
	f.Passive = true
	f.Events[6] = NotifyCall{AtMS: 90000}
	f.Events[7] = NotifyCall{AtMS: 179999}
	r, err = DiagnoseNotifications(f, []string{""})
	if err != nil || r.State != "timeout" || r.EndMS != 180000 || r.Checks != 0 || r.Callbacks != 0 || r.Logged != 8 ||
		r.IDs[7] != 8 || r.Expected != 0 || r.Complete != 0 || !r.Removed || !r.Released {
		t.Fatal(r, err)
	}
}

func TestBridgeNotifyDiagnosticMatching(t *testing.T) {
	samples := []string{"甲\n\n乙", "", "Ａ", "A", "丙"}
	f := NotifyFixture{Events: []NotifyCall{{Body: "甲\r\u200b\n乙"}, {Body: "\u200b"}, {Body: "A"}, {Body: "Ａ"}, {Body: "\x1d丙\x1c"}}}
	r, err := DiagnoseNotifications(f, samples)
	if err != nil || r.Complete != 4 || r.Received != 5 || r.State != "timeout" {
		t.Fatal(r, err)
	}
}

func TestBridgeNotifyUnavailable(t *testing.T) {
	for _, state := range []string{"missing", "busy", "unavailable"} {
		r, err := DiagnoseNotifications(NotifyFixture{Bus: state, Events: []NotifyCall{{Method: "GetCapabilities"}, {Body: "ignored"}}}, nil)
		if err != nil || r.State != state || r.Received != 0 || r.Checks != 0 || r.Removed || r.Released || r.EndMS != 0 || len(r.Capabilities) != 0 {
			t.Fatal(state, r, err)
		}
	}
}

func TestBridgeNotifyValidation(t *testing.T) {
	for _, f := range []NotifyFixture{
		{Seconds: -1}, {Seconds: 181}, {Bus: "unknown"}, {Events: make([]NotifyCall, 1025)},
		{Events: []NotifyCall{{AtMS: -1}}}, {Events: []NotifyCall{{AtMS: 2}, {AtMS: 1}}},
		{Events: []NotifyCall{{Method: "invalid"}}}, {Events: []NotifyCall{{Method: "GetCapabilities", Body: "invalid"}}},
		{Events: []NotifyCall{{Method: "Notify", ID: 1}}}, {Events: []NotifyCall{{Method: "interrupt", ID: 1}}},
	} {
		if _, err := DiagnoseNotifications(f, nil); err == nil {
			t.Fatal("invalid notification fixture accepted")
		}
	}
	if _, err := DiagnoseNotifications(NotifyFixture{}, make([]string, 129)); err == nil {
		t.Fatal("too many samples")
	}
}
