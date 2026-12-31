package main

import (
	"errors"
	"testing"
	"time"
	"wscompute/proto"
	"wscompute/station"
)

func TestVMConnectKeepsPcAgentBoundary(t *testing.T) {
	old := currentVMConnectDeps
	t.Cleanup(func() { currentVMConnectDeps = old })
	t.Setenv("PC_SOCKET", "/tmp/unsafe.sock")
	called := false
	currentVMConnectDeps = vmConnectDeps{launch: func(string) (vmAgentProcess, error) {
		called = true
		return fakeVMProcess{}, nil
	}, status: func(string) (bool, error) { return false, nil }, now: time.Now, sleep: time.Sleep}
	if err := run([]string{"vm", "connect"}); err == nil || !errors.Is(err, errVMConnectSocket) {
		t.Fatalf("invalid vm connect error = %v", err)
	}
	if called {
		t.Fatal("invalid socket launched pc-agent")
	}
}

func TestRunVMFilePutWire(t *testing.T) {
	c := serveOne(t, func(m proto.Msg) proto.Msg {
		if m.T != "vm.files.put" || m.ID != 1 {
			t.Errorf("request %#v", m)
		}
		var q station.VMFileRequest
		if m.Decode(&q) != nil || len(q.ID) != 32 || q.Path != "素材/input.txt" || q.Guest != "/home/dev/input.txt" || q.Yes {
			t.Errorf("copy request %#v", q)
		}
		r, _ := proto.NewMsg("reply", m.ID, station.VMFileResult{Path: q.Guest, Bytes: 17})
		return r
	})
	defer c.close()
	if err := runVMFile(c, "put", []string{"素材/input.txt", "/home/dev/input.txt"}, true); err != nil {
		t.Fatal(err)
	}
}

func TestRunVMFileGetWire(t *testing.T) {
	c := serveOne(t, func(m proto.Msg) proto.Msg {
		if m.T != "vm.files.get" || m.ID != 1 {
			t.Errorf("request %#v", m)
		}
		var q station.VMFileRequest
		if m.Decode(&q) != nil || len(q.ID) != 32 || q.Guest != "/home/dev/result.txt" || !q.Yes {
			t.Errorf("copy request %#v", q)
		}
		r, _ := proto.NewMsg("reply", m.ID, station.VMFileResult{Path: "成果/result.txt", Bytes: 19, Renamed: true})
		return r
	})
	defer c.close()
	if err := runVMFile(c, "get", []string{"--yes", "result.txt"}, true); err != nil {
		t.Fatal(err)
	}
}

func TestVMFileValidation(t *testing.T) {
	if _, err := guestFilePath("../secret", true); err == nil {
		t.Fatal("accepted guest traversal")
	}
	if _, err := guestFilePath(".pc/sync/盖掉之前/file.txt", true); err == nil {
		t.Fatal("accepted private guest path for upload")
	}
	if err := validateVMFileResult(true, "/home/dev/a.txt", station.VMFileResult{Path: "/home/dev/a.txt", Bytes: -1}); err == nil {
		t.Fatal("accepted negative copy size")
	}
	if err := validateVMFileResult(false, "/home/dev/a.txt", station.VMFileResult{Path: "成果/a/b.txt", Bytes: 1}); err == nil {
		t.Fatal("accepted nested result path")
	}
	if err := validateVMFileResult(false, "/home/dev/a.txt", station.VMFileResult{Path: "成果/.result-x.tmp", Bytes: 1}); err == nil {
		t.Fatal("accepted internal result path")
	}
}

func TestOpenVMPageWire(t *testing.T) {
	c := serveOne(t, func(m proto.Msg) proto.Msg {
		if m.T != "vm.desktop.open" || m.ID != 1 {
			t.Errorf("request %#v", m)
		}
		var q struct {
			URL string `json:"url"`
		}
		if m.Decode(&q) != nil || q.URL != "http://127.0.0.1:8123/ready" {
			t.Errorf("open request %#v", q)
		}
		r, _ := proto.NewMsg("reply", m.ID, map[string]any{})
		return r
	})
	defer c.close()
	if err := openVMPage(c, "http://127.0.0.1:8123/ready", true); err != nil {
		t.Fatal(err)
	}
}

func TestOpenVMPageRejectsExternalURL(t *testing.T) {
	if err := openVMPage(&client{}, "https://example.com", false); err == nil {
		t.Fatal("accepted an external URL")
	}
}
