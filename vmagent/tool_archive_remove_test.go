package vmagent

import (
	"encoding/json"
	"os"
	"runtime"
	"strings"
	"testing"

	"wscompute/vmproto"
)

const (
	removeTestID   = "go@1.19"
	removeTestTree = "tools/go-1.19"
)

func openRemoveTestJobs(t *testing.T, base string, runner ToolchainRunner) (*LocalJobs, *os.Root) {
	t.Helper()
	h, err := NewOutputHistory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	j := NewLocalJobsWithToolchainRunner(openTestDisk(t, base), h, runner)
	t.Cleanup(func() {
		j.Close()
		if err := h.Close(); err != nil {
			t.Error(err)
		}
	})
	root, err := j.toolDir()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return j, root
}

func seedRemoveTestTree(t *testing.T, root *os.Root) toolReceipts {
	t.Helper()
	state := toolReceipts{
		Tools: []archiveToolReceipt{
			{ID: removeTestID, Version: "1.19.13", SHA256: strings.Repeat("a", 64)},
			{ID: "java@21", Version: "21.0.1", SHA256: strings.Repeat("b", 64)},
		},
		Base: []string{"tar"}, Apt: aptState{Packages: []string{"jq"}, Pending: []string{"curl"}},
	}
	if err := saveReceipts(root, state); err != nil {
		t.Fatal(err)
	}
	for _, receipt := range state.Tools {
		name := "tools/" + toolDirName(receipt.ID)
		if err := root.MkdirAll(name+"/bin", 0700); err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(receipt)
		if err != nil {
			t.Fatal(err)
		}
		if err := root.WriteFile(name+"/"+toolReceiptFile, data, 0600); err != nil {
			t.Fatal(err)
		}
		if err := root.WriteFile(name+"/bin/fixture", []byte(receipt.ID), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return state
}

func checkRemoveTestFile(t *testing.T, root *os.Root, name, want string) {
	t.Helper()
	if data, err := root.ReadFile(name); err != nil || string(data) != want {
		t.Fatalf("%q: %q %v", name, data, err)
	}
}

func TestToolArchiveRemoveRecordModes(t *testing.T) {
	for mode, runner := range map[string]ToolchainRunner{
		"default": nil, "recording": new(recordingToolRunner), "typed nil": (*LinuxToolchainRunner)(nil),
		"explicit": new(LinuxToolchainRunner),
	} {
		if mode == "explicit" && runtime.GOOS == "linux" {
			continue
		}
		t.Run(mode, func(t *testing.T) {
			j, root := openRemoveTestJobs(t, t.TempDir(), runner)
			seedRemoveTestTree(t, root)
			text, code := j.tools(vmproto.ToolchainRequest{Op: "rm", Tool: removeTestID})
			state, err := readReceipts(root)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "typed nil" || mode == "explicit" {
				if code == 0 || len(state.Tools) != 2 {
					t.Fatal("inactive runner authorized removal", text)
				}
			} else if code != 0 || !strings.Contains(text, "离线安装记录") || len(state.Tools) != 1 {
				t.Fatal("fixture removal", text, code, state.Tools)
			}
			checkRemoveTestFile(t, root, removeTestTree+"/bin/fixture", removeTestID)
		})
	}
}

func TestToolArchiveRemoveInvalidRequest(t *testing.T) {
	j, root := openRemoveTestJobs(t, t.TempDir(), new(LinuxToolchainRunner))
	seedRemoveTestTree(t, root)
	for _, q := range []vmproto.ToolchainRequest{
		{Op: "rm", Tool: "../go@1.19"},
		{Op: "rm", Tool: removeTestID, SHA256: strings.Repeat("a", 64)},
		{Op: "rm", Tool: removeTestID, Packages: []string{"tar"}},
	} {
		if _, code := j.tools(q); code == 0 {
			t.Fatal("accepted invalid request")
		}
	}
	checkRemoveTestFile(t, root, removeTestTree+"/bin/fixture", removeTestID)
	state, err := readReceipts(root)
	if err != nil || len(state.Tools) != 2 {
		t.Fatal("lost state after invalid request")
	}
}
