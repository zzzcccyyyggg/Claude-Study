package pcagent

import "testing"

func TestValidGateSocketRoute(t *testing.T) {
	for _, name := range []string{
		"/run/compute/gate.sock",
		"/run/compute/gate-2.sock",
		"/run/compute/gate-3.sock",
		"/run/workspace-compute/ws01/gate.sock",
		"/run/workspace-compute/ws08/gate-3.sock",
	} {
		if !ValidGateSocketRoute(name) {
			t.Fatalf("valid route rejected: %s", name)
		}
	}
	for _, name := range []string{
		"/run/compute/gate-4.sock",
		"/run/workspace-compute/ws10/gate.sock",
		"/run/workspace-compute/ws09/gate.sock",
		"/run/workspace-compute/ws01/gate.sock/child",
		"/tmp/gate.sock",
		"relative/gate.sock",
	} {
		if ValidGateSocketRoute(name) {
			t.Fatalf("invalid route accepted: %s", name)
		}
	}
}
