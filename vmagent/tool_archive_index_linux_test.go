package vmagent

import (
	"errors"
	"net/http"
	"os"
	"runtime"
	"testing"

	"wscompute/vmproto"
)

func TestToolArchiveIndexRepair(t *testing.T) {
	pins, err := vmproto.Catalog(runtime.GOARCH)
	if err != nil || len(pins) == 0 {
		t.Fatal(err)
	}
	pin := pins[0]
	runner := NewLinuxToolchainRunner()
	downloads := 0
	runner.HTTP.Transport = toolTestTransport(func(*http.Request) (*http.Response, error) {
		downloads++
		return nil, errors.New("fixture has no download")
	})
	j, root := openRemoveTestJobs(t, t.TempDir(), runner)
	name := "tools/" + toolDirName(pin.ID)
	bin := name + "/bin/" + toolBinary(pin.ID)
	if err = root.MkdirAll(name+"/bin", 0700); err != nil {
		t.Fatal(err)
	}
	if err = root.WriteFile(bin, []byte("placeholder only"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = sealToolInstallation(root, name, pin); err != nil {
		t.Fatal(err)
	}
	state := toolReceipts{Base: []string{"tar"}, Apt: aptState{Pending: []string{"jq"}}}
	if err = saveReceipts(root, state); err != nil {
		t.Fatal(err)
	}
	q := vmproto.ToolchainRequest{Op: "add", Tool: pin.ID, SHA256: pin.SHA256}
	check := func(code int, calls int) {
		t.Helper()
		text, rc := j.tools(q)
		if rc != code || downloads != calls {
			t.Fatalf("%s: code %d calls %d", text, rc, downloads)
		}
	}
	if err = root.Mkdir("tools/"+archiveRemovalDir, 0700); err != nil {
		t.Fatal(err)
	}
	check(1, 0)
	if err = root.Remove("tools/" + archiveRemovalDir); err != nil {
		t.Fatal(err)
	}
	check(0, 0)
	before, err := root.Stat(offlineToolFile)
	if err != nil {
		t.Fatal(err)
	}
	check(0, 0)
	latest, err := root.Stat(offlineToolFile)
	if err != nil || !os.SameFile(before, latest) {
		t.Fatal("idempotent registration replaced index", err)
	}
	got, err := readReceipts(root)
	if err != nil || len(got.Tools) != 1 || got.Tools[0].ID != pin.ID || got.Tools[0].SHA256 != pin.SHA256 ||
		len(got.Base) != 1 || got.Base[0] != "tar" || len(got.Apt.Pending) != 1 || got.Apt.Pending[0] != "jq" {
		t.Fatal(got, err)
	}
	if err = root.Remove(bin); err != nil {
		t.Fatal(err)
	}
	check(1, 0)
	if err = root.Rename(name, "tools/retained"); err != nil {
		t.Fatal(err)
	}
	// A stale index must not pretend an absent directory is installed.
	check(1, 1)
	if data, err := readReceipts(root); err != nil || len(data.Tools) != 1 || data.Tools[0] != got.Tools[0] {
		t.Fatal("failed transfer altered inventory", data, err)
	}
}
