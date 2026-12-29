package main

import (
	"errors"
	"slices"
	"wscompute/proto"
	"wscompute/station"
)

// Updated by the same dispatcher that accepts requests, in wire order.
// Station tiers describe local capacity. Policy is the server-side intersection
// and never adds a tier to the local profile.
type grants struct{ task, native bool }

func (g *grants) apply(m proto.Msg) (proto.Policy, error) {
	var p proto.Policy
	if m.T != "policy" || m.ID != 0 || station.DecodeStrict(m.Body, &p) != nil || p.Region != nil && !p.Region.Valid() {
		*g = grants{}
		return proto.Policy{}, errors.New("invalid station policy")
	}
	*g = grants{slices.Contains(p.Allowed, "task"), slices.Contains(p.Allowed, "native")}
	return p, nil
}
func (g grants) allows(m proto.Msg) bool {
	switch m.T {
	case "jobs":
		return true
	case "ls", "du", "get", "put", "mv", "rm", "fixture.folder":
		return g.task || g.native || folderRelease(m)
	case "script":
		return false
	}
	if station.UsesFixedQueue(m) {
		return g.task
	}
	return g.native
}
