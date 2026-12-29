package wxbridge

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHostTreeReservedLayout(t *testing.T) {
	for _, invalid := range []string{"home/ws02/.wxbridge/unknown.json", "home/ws01/.ssh/config", "var/lib/workspace-compute/ws01/pair.json", "run/workspace-compute/ws09/stations.json", "home/ws02/data/transfer/in/../stale", "etc/workspace-mgr/wxbridge/ws00/contacts.json", "study/bridges/ws02/a", "var/lib/workspace-ctl/State.json"} {
		s := BridgeTree{HostStateFile: []byte("{}"), invalid: []byte("{}")}
		dst := filepath.Join(t.TempDir(), "tree")
		if e := s.WriteHostNew(dst); e == nil {
			t.Fatal(invalid)
		}
		if _, e := os.Stat(dst); !os.IsNotExist(e) {
			t.Fatal("invalid input created output")
		}
	}
	s := BridgeTree{HostStateFile: []byte("{}"), "home/alfa/.local/state/pc/station": []byte("1\n")}
	dst := filepath.Join(t.TempDir(), "tree")
	if e := s.WriteHostNew(dst); e != nil {
		t.Fatal(e)
	}
	if _, e := ReadHostTree(dst); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(dst, "unexpected"), []byte("bad"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := ReadHostTree(dst); e == nil {
		t.Fatal("unrecognized host file")
	}
}
