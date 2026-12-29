package gate

import "wscompute/proto"

// longProjectSync identifies requests for which the original gateway uses
// the longer project planning and commit timeouts.
func longProjectSync(m proto.Msg) bool {
	if m.T != "sync.project" {
		return false
	}
	var body struct{ Op string }
	return m.Decode(&body) == nil && (body.Op == "plan" || body.Op == "commit")
}
