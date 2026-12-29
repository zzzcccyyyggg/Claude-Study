package vmproto

import (
	"runtime"
	"testing"
)

func TestReadAndSignalValidation(t *testing.T) {
	if (ExecRead{ID: "task-1", Max: MaxRead, WaitMs: 30000}).Validate() != nil {
		t.Fatal("boundary")
	}
	for _, q := range []ExecRead{{}, {ID: "a", Offset: -1}, {ID: "a", Max: MaxRead + 1}, {ID: "a", WaitMs: 30001}, {ID: "/job"}} {
		if q.Validate() == nil {
			t.Fatal(q)
		}
	}
	for _, sig := range []string{"term", "kill", "int", ""} {
		if ((ExecSignal{ID: "x", Signal: sig}).Validate() == nil) != (sig == "term" || sig == "kill") {
			t.Fatal(sig)
		}
	}
	h := Hello{Role: "station", Nonce: make([]byte, 32), Version: 1}
	if h.Validate() != nil {
		t.Fatal(h)
	}
	h.Nonce = h.Nonce[:31]
	if h.Validate() == nil {
		t.Fatal("short nonce")
	}
	if (&Error{Code: "bad", Msg: "range"}).Error() != "bad: range" {
		t.Fatal("message")
	}
}
func TestDesktopAddress(t *testing.T) {
	for _, s := range []string{"https://[::1]:8080/doc", "http://localhost", "http://127.0.0.1:3000/#top"} {
		if (DesktopOpen{URL: s}).Validate() != nil {
			t.Fatal(s)
		}
	}
	for _, s := range []string{"http://user@localhost", "http://localhost:", "https://localhost:0", "http://localhost:65536", "http://localhost.invalid", "file:///a", "\nhttp://127.0.0.1"} {
		if (DesktopOpen{URL: s}).Validate() == nil {
			t.Fatal(s)
		}
	}
}
func TestCatalogRequests(t *testing.T) {
	pins, err := Catalog(runtime.GOARCH)
	if err != nil || len(pins) == 0 {
		t.Fatal(err)
	}
	for _, pin := range pins {
		q := ToolchainRequest{Op: "add", Tool: pin.ID, SHA256: pin.SHA256}
		if q.Validate() != nil {
			t.Fatal(q)
		}
		q.SHA256 = ""
		if q.Validate() == nil {
			t.Fatal(q)
		}
	}
	apt := ToolchainRequest{Op: "apt", Packages: []string{"git"}}
	if apt.Validate() != nil || apt.IsOwnerRemove() {
		t.Fatal(apt)
	}
	apt.Op = "owner-apt-remove"
	if !apt.IsOwnerRemove() {
		t.Fatal(apt)
	}
	apt.Op = "apt"
	apt.Packages = append(apt.Packages, "git")
	if apt.Validate() == nil {
		t.Fatal(apt)
	}
}
