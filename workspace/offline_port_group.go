package workspace

import (
	"os"
	"time"
)

// The deployment reads a single manager setting before dispatch. Older
// offline exports omit the entire manager config and carry the group in
// their inventory or index. A supplied {} explicitly selects group zero.
type offlinePortGroup struct {
	supplied bool
	group    int
}

func readOfflinePortGroup(root *os.Root) (offlinePortGroup, error) {
	raw, err := offlineOptional(root, "opt/workspace-mgr", "config.json", ManagedReadLimit)
	if err != nil {
		return offlinePortGroup{}, badGroup()
	}
	if raw == nil {
		return offlinePortGroup{}, nil
	}
	// Reject ambiguous top-level names. Do not copy, return or interpret
	// any other setting from this optional document.
	group, err := portGroupValue(stateObject(raw))
	if err != nil {
		return offlinePortGroup{}, err
	}
	return offlinePortGroup{supplied: true, group: group}, nil
}

// A request can wait on stdin. Recheck the selected group just before
// publishing changes, including presence vs. an explicit group zero.
func (c *offlineControl) prepareWrite(clock func() time.Time) error {
	c.now = clock().UTC()
	current, err := readOfflinePortGroup(c.root)
	if err != nil || current != c.portGroup {
		return badGroup()
	}
	return nil
}
