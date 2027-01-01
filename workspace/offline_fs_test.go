package workspace

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOfflineRootRejectsPathsUnsupportedActionsAndBackups(t *testing.T) {
	root := newOfflineTest(t)
	original := offlineTestGet(t, root, testStatePath)
	for _, bad := range []string{".", "", "relative", filepath.VolumeName(root) + string(filepath.Separator),
		root + string(filepath.Separator) + "..", "//invalid/share", root + "\x00"} {
		offlineTestRun(t, bad, "", 2, "wxbridge-mode", "ws02", "auto")
	}
	for _, argv := range [][]string{{"set-component", "ws07", "files", "off"}, {"compute", "register-key", "ws07"},
		{"start", "ws02"}, {"destroy", "ws07", "--delete-home"}, {"wxbridge-mode", "../x", "manual"}} {
		offlineTestRun(t, root, "", 2, argv...)
	}
	for _, marker := range []string{"study/session.bin", "study/host.json"} {
		offlineTestPut(t, root, marker, []byte("backup"))
		offlineTestRun(t, root, "", 3, "wxbridge-mode", "ws02", "auto")
		offlineTestRun(t, root, "", 0, "wxbridge-status", "ws02")
		if err := os.Remove(filepath.Join(root, marker)); err != nil {
			t.Fatal(err)
		}
	}
	if !bytes.Equal(original, offlineTestGet(t, root, testStatePath)) {
		t.Fatal("blocked command changed inventory")
	}
	if _, err := os.Stat(filepath.Join(root, "etc")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("blocked command created directories")
	}
}

func TestOfflineRootLocksRacingWriters(t *testing.T) {
	root := newOfflineTest(t)
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	done := make(chan error, 1)
	go func() {
		defer reader.Close()
		_, err := RunOfflineRoot(root, []string{"set-contacts", "ws02"}, reader)
		done <- err
	}()
	// The synchronous pipe write finishes only after the first command has
	// taken the directory lock and started reading its document.
	if _, err := io.WriteString(writer, `{"contacts":[{"name":"小李"}]}`); err != nil {
		t.Fatal(err)
	}
	offlineTestRun(t, root, "", 5, "wxbridge-mode", "ws02", "auto")
	writer.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	offlineTestRun(t, root, "", 0, "wxbridge-mode", "ws02", "auto")
	if _, err := os.Lstat(filepath.Join(root, offlineStateDir, offlineLock)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("leaked lock")
	}
}

func TestOfflineRootRejectsLinkedAndOversizedState(t *testing.T) {
	root := newOfflineTest(t)
	name := filepath.Join(root, testStatePath)
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.Link(name, outside); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}
	offlineTestRun(t, root, "", 6, "wxbridge-mode", "ws02", "auto")
	if err := os.Remove(outside); err != nil {
		t.Fatal(err)
	}
	offlineTestPut(t, root, testStatePath, []byte(strings.Repeat(" ", 512<<10)+"{}"))
	offlineTestRun(t, root, "", 6, "wxbridge-status", "ws02")
}

func TestOfflineRootRejectsSymlinkedAncestorAndControl(t *testing.T) {
	root := newOfflineTest(t)
	alias := filepath.Join(bridgeHomeDir(t), "linked")
	if err := os.Symlink(root, alias); err != nil {
		t.Skipf("symbolic links unavailable: %v", err)
	}
	offlineTestRun(t, alias, "", 2, "wxbridge-mode", "ws02", "auto")
	outside := bridgeHomeDir(t)
	if err := os.Symlink(outside, filepath.Join(root, "etc")); err != nil {
		t.Fatal(err)
	}
	offlineTestRun(t, root, "", 6, "wxbridge-mode", "ws02", "auto")
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatal("wrote through directory link", entries, err)
	}
}
