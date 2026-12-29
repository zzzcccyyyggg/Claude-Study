package workspace

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestFilesListAndInfo(t *testing.T) {
	m := New()
	if rows := m.FilesList().Workspaces; rows == nil || len(rows) != 0 {
		t.Fatal(rows)
	}
	w, err := m.Allocate(CreateRequest{User: "example"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.FilesInfo("unknown"); err != ErrNotFound {
		t.Fatal(err)
	}
	if _, err = m.FilesInfo(w.ID); err != ErrState {
		t.Fatal(err)
	}
	if list := m.FilesList().Workspaces; len(list) != 1 || list[0].ID != w.ID || list[0].User != "example" || list[0].Files.OK {
		t.Fatal(list)
	}
	if err = m.Provision(w.ID); err != nil {
		t.Fatal(err)
	}
	status, err := m.FilesInfo(w.ID)
	if err != nil || status.Files.OK || status.User != "" || status.State != "stopped" ||
		status.Files.User != w.ID+"f" || status.Files.WorkspaceUser != w.User || status.Files.SyncDir != "data" ||
		status.Files.HostKey != nil || status.Files.Keys == nil {
		t.Fatal(status, err)
	}
	raw, _ := json.Marshal(status)
	if bytes.Contains(raw, []byte("/home")) || !bytes.Contains(raw, []byte(`"hostKey":null`)) {
		t.Fatal(string(raw))
	}
	c, err := m.Create(CreateRequest{Role: Comm, Target: w.ID})
	if err != nil {
		t.Fatal(err)
	}
	if m.Start(w.ID) != nil || m.Start(c.ID) != nil {
		t.Fatal("start")
	}
	for _, keyed := range []bool{false, true} {
		if err = m.SetFileLink(c.ID, Xfer{Enabled: true, Keyed: keyed}); err != nil {
			t.Fatal(err)
		}
		rows := m.FilesList().Workspaces
		if len(rows) != 2 || rows[0].ID != w.ID || rows[1].ID != c.ID || !rows[0].Files.OK || !rows[1].Files.OK ||
			(len(rows[0].Files.Keys) == 1) != keyed || len(rows[1].Files.Keys) != 0 {
			t.Fatal(rows)
		}
	}
	if err = m.SetComponent(w.ID, "files", false); err != nil {
		t.Fatal(err)
	}
	status, err = m.FilesInfo(w.ID)
	if err != nil || status.Files.OK || m.AuthorizeFiles(c.ID, w.ID) == nil {
		t.Fatal(status, err)
	}
	if err = m.Destroy(w.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err = m.FilesInfo(w.ID); err != ErrState {
		t.Fatal(err)
	}
	if rows := m.FilesList().Workspaces; len(rows) != 1 || rows[0].ID != c.ID {
		t.Fatal(rows)
	}
}

func TestFilesObservation(t *testing.T) {
	m := New()
	w, err := m.Create(CreateRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		obs FileObservation
		ok  bool
	}{
		{FileObservation{}, false},
		{FileObservation{Active: "active", Sub: "running", Listening: true}, true},
		{FileObservation{Active: "active", Sub: "running", Present: true}, false},
		{FileObservation{Active: "active", Sub: "exited", Present: true, Listening: true}, false},
		{FileObservation{Active: "failed", Sub: "running", Present: true, Listening: true}, false},
	} {
		info, err := m.FilesInfoObserved(w.ID, test.obs)
		if err != nil || info.Files.OK != test.ok || info.Files.Unit.Present != test.obs.Present || info.Files.Unit.Active == "" || info.Files.Unit.Sub == "" {
			t.Fatal(info, err)
		}
	}
	if info, _ := m.FilesInfo(w.ID); info.Files.OK {
		t.Fatal("observation persisted")
	}
}
