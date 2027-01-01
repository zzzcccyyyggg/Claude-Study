package workspace

import (
	"bytes"
	"testing"
)

const resourceInput = "MAX_RUNNING=03\nMAX_SHARED=0\nHOST_RESERVE_MB=2048\nRESERVED_PORTS=7773,7771\nRESERVED_PORTS=7771\n"

func TestOfflineRootTaskResourceLimits(t *testing.T) {
	root := taskPolicyRoot(t)
	apply := func(mode string) []byte {
		raw := []byte("COMM=private,group\n" + resourceInput + "COMPUTE=" + mode + "\nCOMPUTE_STATIONS=2\n")
		offlineTestPut(t, root, testLimits, raw)
		return raw
	}
	// nativeFixture uses the second synthetic group (7768..7775).
	offlineTestPut(t, root, testLimits, []byte("COMPUTE=task\nRESERVED_PORTS=6771\n"))
	offlineTestRun(t, root, taskEnable, 3, "compute", "set", "ws07")
	raw := apply("task")
	offlineTestRun(t, root, taskEnable, 0, "compute", "set", "ws07")
	if !bytes.Equal(raw, offlineTestGet(t, root, testLimits)) || string(offlineTestGet(t, root, taskPolicyPath)) != taskAllowed {
		t.Fatal("edited installation when selecting a fixed task")
	}
	for _, mode := range []string{"off", "task"} {
		raw = apply(mode)
		checkOfflineLimits(t, root, 0, 1)
		checkOfflineLimits(t, root, 0, 0)
		want := disabledTaskPolicy
		if mode == "task" {
			want = taskDenied
		}
		if !bytes.Equal(offlineTestGet(t, root, testLimits), raw) || string(offlineTestGet(t, root, taskPolicyPath)) != want {
			t.Fatalf("resource lines or grant changed (%s)", mode)
		}
	}
}
