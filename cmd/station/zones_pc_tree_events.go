package main

// Index is one-based across all requested directories, including files
// kept or skipped by the client. The download path verifies the actual
// list length and that each observation names a transfer attempt.
type pcTreeEvent struct {
	Index int    `json:"index"`
	Code  string `json:"code"`
}

// A nil slice preserves the original no-fault request. A non-nil empty
// list has no canonical history representation and is rejected.
func validTreeEvents(events []pcTreeEvent) bool {
	if events == nil {
		return true
	}
	if len(events) == 0 || len(events) > maxPCMembers {
		return false
	}
	last := 0
	for i, e := range events {
		if e.Index <= last || e.Index > maxPCMembers {
			return false
		}
		switch e.Code {
		case "write", "failed":
		case "offline":
			if i != len(events)-1 {
				return false
			}
		default:
			return false
		}
		last = e.Index
	}
	return true
}
