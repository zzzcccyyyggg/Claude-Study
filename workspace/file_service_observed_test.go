package workspace

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

const failedFileService = `{"files":{"active":"failed","sub":"failed","present":true,"listening":false}}`

func TestLifecycleFileServiceUnavailable(t *testing.T) {
	m := New()
	id := lifecycleCreate(t, m, CreateRequest{}, true)
	v, err := m.StartObserved(id, []byte(failedFileService))
	if err != nil || v.State != "running" || v.DerivedState != "running" || !v.ServiceLive ||
		!v.Lifecycle.DesktopOK || !v.Lifecycle.Enabled || v.FailedStep != nil || v.Lifecycle.Files == nil ||
		!m.HasFileServiceObservations() || m.HasPendingComponents() {
		t.Fatalf("optional file service interrupted startup: %+v, %v", v, err)
	}
	v.Lifecycle.Files.Unit.Active = "changed"
	probe, err := m.FilesInfoObserved(id, FileObservation{Active: "active", Sub: "running", Listening: true})
	must(t, err)
	if !probe.Files.OK {
		t.Fatal("one-shot query did not use its own observation")
	}
	for range 2 {
		info, err := m.FilesInfo(id)
		must(t, err)
		list := m.FilesList().Workspaces
		want := FileUnit{Name: id + "-files.service", Active: "failed", Sub: "failed", Present: true}
		if len(list) != 1 || !reflect.DeepEqual(list[0].Files, info.Files) || info.Files.OK || info.Files.Unit != want {
			t.Fatalf("inconsistent file status: %+v, %+v", info, list)
		}
		view, err := m.LifecycleStatus(id)
		must(t, err)
		raw, err := json.Marshal(view.Lifecycle)
		must(t, err)
		var fields map[string]json.RawMessage
		must(t, json.Unmarshal(raw, &fields))
		if string(fields["files"]) != `{"unit":{"name":"ws01-files.service","active":"failed","sub":"failed","present":true},"ok":false}` {
			t.Fatal("missing or unexpected service fields", string(raw))
		}
	}
}

func TestLifecycleFileServiceStrictReceipts(t *testing.T) {
	m := New()
	id := lifecycleCreate(t, m, CreateRequest{}, false)
	_, err := m.StartObserved(id, []byte(failedFileService))
	must(t, err)
	history := m.History(id)
	before, _ := m.LifecycleStatus(id)
	for _, raw := range []string{
		`{"files":null}`, `{"files":{}}`, `{"files":true}`,
		`{"files":{"active":"active","sub":"running","present":true}}`,
		strings.Replace(failedFileService, `"sub"`, `"sub":"failed","sub"`, 1),
		strings.Replace(failedFileService, `"present"`, `"name":"other","present"`, 1),
		strings.Replace(failedFileService, `true`, `"true"`, 1),
		strings.Replace(failedFileService, `"failed"`, `"diagnostics"`, 1),
		strings.Replace(failedFileService, `"failed"`, `"active"`, 1),
		`{"failAt":"enable",` + failedFileService[1:],
		`{"firewallFailed":true,` + failedFileService[1:],
	} {
		v, e := m.StartObserved(id, []byte(raw))
		if e == nil || !reflect.DeepEqual(v, before) || !reflect.DeepEqual(history, m.History(id)) {
			t.Fatalf("bad receipt changed state: %s, %+v, %v", raw, v, e)
		}
	}
	if v, e := m.StopObserved(id, []byte(failedFileService)); e == nil || !reflect.DeepEqual(v, before) {
		t.Fatal("accepted service result on stop")
	}
	must(t, m.SetComponent(id, "files", false))
	if v, e := m.StartObserved(id, []byte(failedFileService)); e == nil || v.Changed || m.HasFileServiceObservations() {
		t.Fatal("recorded a result for a disabled service")
	}
}

func TestLifecycleFileServiceRetryAndStageOrder(t *testing.T) {
	m := New()
	id := lifecycleCreate(t, m, CreateRequest{}, true)
	check := func(want bool) {
		t.Helper()
		v, err := m.LifecycleStatus(id)
		must(t, err)
		if m.HasFileServiceObservations() != want || (v.Lifecycle.Files != nil) != want ||
			want && (v.Lifecycle.Files.OK || v.Lifecycle.Files.Unit.Active != "failed") {
			t.Fatalf("unexpected receipt: %+v", v.Lifecycle.Files)
		}
	}
	_, err := m.StartObserved(id, []byte(failedFileService))
	must(t, err)
	_, err = m.SetPortObserved(id, 6769, nil)
	must(t, err)
	must(t, m.SetComponent(id, "rdp", false))
	check(true)
	for _, raw := range []string{`{"firewallFailed":true}`, `{"failAt":"enable"}`} {
		if _, err = m.StartObserved(id, []byte(raw)); err == nil {
			t.Fatal("expected early interruption")
		}
		check(true)
	}
	_, err = m.StartObserved(id, []byte(failedFileService))
	must(t, err)
	for _, stage := range []string{"desktop", "forward"} {
		if _, err = m.StopObserved(id, []byte(`{"failAt":"`+stage+`"}`)); err == nil {
			t.Fatal("expected stop interruption")
		}
		check(stage == "desktop") // files.stop precedes the forwarder
	}
	_, err = m.StartObserved(id, []byte(failedFileService))
	must(t, err)
	_, err = m.StartObserved(id, nil) // running also retries the optional service
	must(t, err)
	check(false)
	info, err := m.FilesInfo(id)
	must(t, err)
	if !info.Files.OK {
		t.Fatal("ordinary successful retry failed")
	}
}

func TestLifecycleFileServiceResolution(t *testing.T) {
	m := New()
	id := lifecycleCreate(t, m, CreateRequest{}, false)
	for _, action := range []string{"component", "failure", "stop", "start", "observed-stop", "destroy"} {
		_, err := m.StartObserved(id, []byte(failedFileService))
		must(t, err)
		switch action {
		case "component":
			must(t, m.SetComponent(id, "files", true))
		case "failure":
			if _, err = m.ApplyComponent(id, "files", true, []byte(`{"fail":"start:files"}`)); err == nil || !m.HasPendingComponents() {
				t.Fatal("lost component failure")
			}
		case "stop":
			must(t, m.Stop(id))
		case "start":
			must(t, m.Start(id))
		case "observed-stop":
			_, err = m.StopObserved(id, nil)
			must(t, err)
		case "destroy":
			must(t, m.Destroy(id, true))
		}
		if m.HasFileServiceObservations() {
			t.Fatal("stale startup observation", action)
		}
	}
}

func TestLifecycleFileServiceIndependentLink(t *testing.T) {
	m := New()
	w := create(t, m, CreateRequest{})
	c := pair(t, m, w, "合成")
	runObservedFileLink(t, m, c.ID, "add", "", 0)
	runObservedFileLink(t, m, c.ID, "key", "", 0)
	for _, tc := range []struct {
		raw  string
		code int
		ok   bool
	}{
		{failedFileService, 3, false},
		{`{"files":{"active":"unknown","sub":"unknown","present":false,"listening":false}}`, 3, false},
		{`{"files":{"active":"inactive","sub":"dead","present":true,"listening":true}}`, 3, false},
		{`{"files":{"active":"active","sub":"running","present":true,"listening":false}}`, 0, false},
		{`{"files":{"active":"active","sub":"running","present":false,"listening":true}}`, 0, true},
	} {
		v, err := m.StartObserved(w.ID, []byte(tc.raw))
		must(t, err)
		if v.Lifecycle.Files.OK != tc.ok {
			t.Fatal("confused unit state, presence and listener", tc.raw)
		}
		runObservedFileLink(t, m, c.ID, "key", "", tc.code)
		must(t, m.AuthorizeFiles(c.ID, w.ID))
		must(t, m.Authorize(c.ID, w.ID))
		if !m.StoredFileGrant(c.ID, w.ID) {
			t.Fatal("startup changed an existing allocation")
		}
	}
	// A positive file-service sample cannot override loss of the main
	// workspace service. Preserve the old stop guard in addition to the
	// file service's independent active/running condition.
	_, err := m.Observe(w.ID, Observation{})
	must(t, err)
	runObservedFileLink(t, m, c.ID, "key", "", 3)
	_, err = m.StartObserved(c.ID, []byte(failedFileService))
	must(t, err)
	_, err = m.StartObserved(w.ID, nil)
	must(t, err)
	cinfo, _ := m.FilesInfo(c.ID)
	winfo, _ := m.FilesInfo(w.ID)
	if !m.HasFileServiceObservations() || cinfo.Files.OK || !winfo.Files.OK {
		t.Fatal("mixed observations from two workspaces")
	}
}

func TestLifecycleFileServiceOldProjection(t *testing.T) {
	m := New()
	id := lifecycleCreate(t, m, CreateRequest{}, false)
	v, err := m.StartObserved(id, nil)
	must(t, err)
	oldJSON, err := json.Marshal(v)
	must(t, err)
	oldState, err := m.NativeState()
	must(t, err)
	if bytes.Contains(oldJSON, []byte(`"files":{`)) || m.HasFileServiceObservations() {
		t.Fatal("ordinary start unexpectedly added service fields")
	}
	_, err = m.StartObserved(id, []byte(failedFileService))
	must(t, err)
	bare, err := m.NativeState()
	must(t, err)
	if !bytes.Equal(bare, oldState) || !m.HasFileServiceObservations() {
		t.Fatal("plain records must stay unchanged and require history")
	}
	v, err = m.StartObserved(id, []byte("{}"))
	must(t, err)
	got, err := json.Marshal(v)
	must(t, err)
	if !bytes.Equal(got, oldJSON) || m.HasFileServiceObservations() {
		t.Fatal("ordinary start did not restore old projection")
	}
}
