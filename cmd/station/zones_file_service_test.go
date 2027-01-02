package main

import (
	"errors"
	"testing"

	"wscompute/workspace"
)

func TestFileServiceStartRecovery(t *testing.T) {
	for _, tc := range []struct {
		name, active, sub string
		listening         bool
	}{
		{"failed", "failed", "failed", false},
		{"listener-only", "inactive", "dead", true},
		{"unit-only", "active", "running", false},
		{"ready", "active", "running", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := collectionStart(t, false)
			const id = "ws01"
			want := workspace.FileUnit{Name: id + "-files.service", Active: tc.active, Sub: tc.sub, Present: true}
			ok := tc.active == "active" && tc.sub == "running" && tc.listening
			payload := nativeJSON(row{"files": workspace.FileObservation{Active: tc.active, Sub: tc.sub, Present: true, Listening: tc.listening}})
			retireAdmin(f, true, string(payload), "start", id)
			check := func() {
				t.Helper()
				before := len(f.z.history.Events)
				state := retireAdmin(f, true, "", "status", id)["data"].(workspace.LifecycleView)
				info := retireAdmin(f, true, "", "files-info", id)["data"].(workspace.FilesInfoResult)
				list := retireAdmin(f, true, "", "files-list")["data"].(workspace.FilesListResult).Workspaces
				if state.State != "running" || !state.ServiceLive || !f.z.ingressReady() || !state.Lifecycle.Enabled || state.Lifecycle.Files == nil ||
					state.Lifecycle.Files.Unit != want || state.Lifecycle.Files.OK != ok ||
					info.Files.Unit != want || info.Files.OK != ok || len(list) != 2 || list[0].ID != id || list[0].Files.Unit != want || list[0].Files.OK != ok {
					t.Fatalf("wrong lifecycle, details or list: %#v %#v %#v", state.Lifecycle, info.Files, list)
				}
				if !f.z.manager.HasFileServiceObservations() || f.z.manager.HasPendingComponents() || len(f.z.history.Events) != before {
					t.Fatal("lost the observation, changed a selection or persisted a read")
				}
				if _, err := f.z.hostFiles(false); !errors.Is(err, errHostTree) {
					t.Fatal("lossy ordinary export", err)
				}
			}
			check()
			f.restart()
			check()
			f = hostCycle(t, f, true)
			check()
			retireAdmin(f, false, `{"firewallFailed":true}`, "start", id)
			check()
			retireAdmin(f, true, "", "start", id)
			f.restart()
			if f.z.manager.HasFileServiceObservations() || !retireAdmin(f, true, "", "files-info", id)["data"].(workspace.FilesInfoResult).Files.OK {
				t.Fatal("fresh startup did not replace the earlier observation")
			}
			f = hostCycle(t, f, false)
			if retireAdmin(f, true, "", "status", id)["data"].(workspace.LifecycleView).Lifecycle.Files != nil {
				t.Fatal("invented a service observation")
			}
		})
	}
}

func TestFileServiceStartWithGroupNotice(t *testing.T) {
	tree, _ := groupNoticeTree(t)
	f := groupNoticeRead(t, tree)
	id := groupNoticePeek(t, f, groupNoticeBody)
	retireAdmin(f, true, `{"files":{"active":"failed","sub":"failed","present":true,"listening":false}}`, "start", "ws01")
	f = hostCycle(t, f, true)
	if groupNoticePeek(t, f, groupNoticeBody) != id || !f.z.manager.HasFileServiceObservations() {
		t.Fatal("lost pending notice or service status")
	}
	f.send(zoneInput{Op: "ack", ID: id}, "ack")
	retireAdmin(f, true, "", "set-component", "ws01", "files", "on")
	f.restart()
	if f.z.manager.HasFileServiceObservations() {
		t.Fatal("did not retry the file service")
	}
	assertGroupRestart(t, hostCycle(t, f, false))
}
