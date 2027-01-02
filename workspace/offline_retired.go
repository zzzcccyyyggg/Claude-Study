package workspace

import "os"

// An ordinary copy can retain the former target of a communication zone
// after a keep-home removal. Never bind the two records, return the manager,
// or use this exception for mutation, individual status, import or replay.
func offlineRetiredSummary(root *os.Root, raw []byte, name string, group offlinePortGroup) (any, error) {
	m, rows, err := decodeNativeUnits(raw, false)
	if err != nil {
		return nil, offlineStateFailure()
	}
	closed := func(comm, target *unit) bool {
		// loadNativeRole checks the exact pair of booleans in each object.
		// Missing or null fields otherwise look identical to explicit false.
		fields := stateObject(rows[comm.ID])
		return target.State == "destroyed" && target.HomeKept &&
			fields.present("link") && fields.present("xfer") &&
			*comm.Link == (Link{}) && *comm.Xfer == (Xfer{})
	}
	if !m.validNativeRows(closed) {
		return nil, offlineStateFailure()
	}
	switch name {
	case "files-list":
		return offlineFilesList(root, m.List()), nil
	case "host-status":
		limits, err := offlineLimits(root)
		if err != nil {
			return nil, err
		}
		ctl := offlineControl{root: root, manager: m, limits: limits, portGroup: group}
		return ctl.hostStatus(ParseHostFeatures(limits))
	}
	return nil, offlineStateFailure()
}
