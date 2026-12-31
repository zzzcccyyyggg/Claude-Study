package pcagent

import "regexp"

// gateSocketRoute is the deployment namespace accepted by both the one-shot
// client and the resident pc-agent.
var gateSocketRoute = regexp.MustCompile(`^/run/(compute/gate|workspace-compute/ws0[1-8]/gate)(-2|-3)?[.]sock$`)

// ValidGateSocketRoute reports whether name belongs to an installed compute
// gate slot. Linux callers still perform owner, mode, link-count and peer-UID
// checks before connecting.
func ValidGateSocketRoute(name string) bool { return gateSocketRoute.MatchString(name) }
