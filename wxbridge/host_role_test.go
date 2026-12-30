package wxbridge

import (
	"fmt"
	"testing"
)

func TestHostRolePaths(t *testing.T) {
	const dir = "etc/systemd/system/"
	const leaf = ".d/50-workspace-comm.conf"
	tree := BridgeTree{HostStateFile: []byte("{}")}
	for i := 1; i <= 8; i++ {
		for _, s := range []string{".slice", ".service", "-desktop.service", "-setup.service"} {
			tree[dir+fmt.Sprintf("ws%02d", i)+s+leaf] = []byte("test")
		}
	}
	if err := ValidateHostTree(tree); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"ws00.slice" + leaf, "ws09.service" + leaf, "ws01-net.service" + leaf, "WS01.slice" + leaf, "ws01.desktop.service" + leaf, "ws01.service.d/custom.conf", "ws01.service.d/50-workspace-comm.conf.bak", "ws01.slice.d/nested/50-workspace-comm.conf", "ws01.service", "ws01.service.d/../50-workspace-comm.conf", "ws01.service.d/50-workspace-comm.CONF"} {
		tree[dir+key] = []byte("foo")
		if ValidateHostTree(tree) == nil {
			t.Fatal(key)
		}
		delete(tree, dir+key)
	}
	tree[dir+"ws01.slice"+leaf] = make([]byte, 4097)
	if ValidateHostTree(tree) == nil {
		t.Fatal("accepted oversized role file")
	}
}
