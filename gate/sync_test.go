package gate

import (
	"testing"
	"wscompute/proto"
)

func TestLongSync(t *testing.T) {
	for _, op := range []string{"begin", "manifest", "plan", "abort", "blob", "commit"} {
		m, _ := proto.NewMsg("sync.project", 1, map[string]string{"op": op})
		if longProjectSync(m) != (op == "plan" || op == "commit") {
			t.Fatal(op)
		}
		m.T = "other"
		if longProjectSync(m) {
			t.Fatal("not sync")
		}
	}
}
