package hostinstall

import (
	"bytes"
	"cmp"
	"fmt"
	"slices"
	"strings"

	"wscompute/workspace"
)

// Identity describes a user and its same-name primary group in an empty
// offline root. Groups lists supplementary GIDs only. Numeric IDs are
// synthetic and do not depend on the machine generating the files.
type Identity struct {
	Name   string `json:"name"`
	ID     string `json:"id"`
	Role   string `json:"role"`
	UID    int    `json:"uid"`
	GID    int    `json:"gid"`
	Groups []int  `json:"groups"`
	Home   string `json:"home"`
}

func accountID(id string) bool {
	return len(id) == 4 && id[:3] == "ws0" && id[3] >= '1' && id[3] <= '8'
}

func accountName(id, name string) bool {
	if name == id {
		return true
	}
	// Reserve all eight slots, including service names whose account
	// might only be needed when a component is later enabled.
	service := len(name) == 5 && accountID(name[:4]) && strings.ContainsAny(name[4:], "fcem")
	return !service && !accountID(name) && workspace.ValidHomeName(name)
}

// IdentitiesWithGates uses the caller's paired or pending work IDs because
// workspace.Record holds no station inventory. Both work and communication
// areas can have their own files component, independent of Xfer or Link.
func IdentitiesWithGates(records []workspace.Record, gateIDs []string) ([]Identity, error) {
	requests := []Identity{}
	for _, r := range records {
		switch r.State {
		case "destroyed":
			continue
		case "running", "stopped":
		default:
			return nil, workspace.ErrState
		}
		if r.Role != workspace.Work && r.Role != workspace.Comm {
			return nil, workspace.ErrInvalid
		}
		user := r.User
		if user == "" {
			user = r.ID
		}
		requests = append(requests, Identity{ID: r.ID, Name: user, Role: r.Role})
		// Old records default to all components on (lifecycle.component_on).
		if on, present := r.Components["files"]; !present || on {
			requests = append(requests, Identity{ID: r.ID, Role: "file"})
		}
	}
	for _, id := range gateIDs {
		requests = append(requests, Identity{ID: id, Role: "gate"})
	}
	return layoutAccounts(requests)
}

// layoutAccounts derives fixed fields from the slot and role alone, so a
// hand-edited Identity cannot supply another UID, home or group membership.
func layoutAccounts(requests []Identity) ([]Identity, error) {
	rows := make([]Identity, 0, len(requests))
	names := map[string]bool{}
	owners := map[string]string{}
	for _, req := range requests {
		if !accountID(req.ID) {
			return nil, workspace.ErrInvalid
		}
		n := int(req.ID[3] - '0')
		row := Identity{ID: req.ID, Role: req.Role, Groups: []int{}}
		switch req.Role {
		case workspace.Work, workspace.Comm:
			if owners[req.ID] != "" || !accountName(req.ID, req.Name) {
				return nil, workspace.ErrInvalid
			}
			owners[req.ID] = req.Role
			row.Name, row.UID = req.Name, 1100+n
			row.Home = "/home/" + req.Name
		case "file":
			row.Name, row.UID = req.ID+"f", 2100+n
			row.Home = "/var/lib/workspace-files/" + req.ID
		case "gate":
			row.Name, row.UID = req.ID+"c", 4100+n
			row.Home = "/var/lib/workspace-compute/" + req.ID
			row.Groups = []int{1100 + n}
		default:
			return nil, workspace.ErrInvalid
		}
		if names[row.Name] {
			return nil, workspace.ErrInvalid
		}
		names[row.Name] = true
		row.GID = row.UID
		rows = append(rows, row)
	}
	for _, row := range rows {
		if owners[row.ID] == "" || row.Role == "gate" && owners[row.ID] != workspace.Work {
			return nil, workspace.ErrInvalid
		}
	}
	slices.SortFunc(rows, func(a, b Identity) int {
		return cmp.Or(cmp.Compare(a.ID, b.ID), cmp.Compare(a.UID, b.UID))
	})
	return rows, nil
}

// AccountFiles returns complete passwd and group file contents. All passwords
// are locked. The reserved management group owns state.json and has no members.
func AccountFiles(ids []Identity) (passwd, group []byte, err error) {
	rows, err := layoutAccounts(ids)
	if err != nil {
		return nil, nil, err
	}
	input := make(map[string]Identity, len(ids))
	for _, row := range ids {
		input[row.Name] = row
	}
	for _, want := range rows {
		got := input[want.Name]
		if got.ID != want.ID || got.Role != want.Role || got.UID != want.UID || got.GID != want.GID ||
			got.Home != want.Home || !slices.Equal(got.Groups, want.Groups) {
			return nil, nil, workspace.ErrInvalid
		}
	}
	var users, groups bytes.Buffer
	users.WriteString("root:!:0:0:root:/root:/bin/sh\n")
	groups.WriteString("root:x:0:\nwsmgr:x:6100:\n")
	for _, row := range rows {
		comment, shell, member := "", "/bin/bash", ""
		switch row.Role {
		case workspace.Work, workspace.Comm:
			comment = "workspace-mgr " + row.ID
			if gate, ok := input[row.ID+"c"]; ok {
				member = gate.Name
			}
		case "gate":
			shell = "/bin/sh"
		}
		fmt.Fprintf(&users, "%s:!:%d:%d:%s:%s:%s\n", row.Name, row.UID, row.GID, comment, row.Home, shell)
		fmt.Fprintf(&groups, "%s:x:%d:%s\n", row.Name, row.GID, member)
	}
	return users.Bytes(), groups.Bytes(), nil
}
