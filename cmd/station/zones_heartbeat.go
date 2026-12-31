package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"

	"wscompute/workspace"
	"wscompute/wxbridge"
)

// Only the launcher can supply a home directory. No name from an event,
// snapshot or HTTP request is interpreted as a host path.
type homeOptions struct {
	dir     string
	publish bool
	runtime bool
}

func storedOptions(store string, args []string) (homeOptions, stationToolset, error) {
	var opt homeOptions
	if len(args) > 0 && (args[0] == "-bridge-homes" || args[0] == "-publish-homes" || args[0] == "-bridge-runtime") {
		if len(args) < 2 || args[1] == "" || separateTrees(store, args[1]) != nil {
			return opt, stationToolset{}, wxbridge.ErrStoreUnsafe
		}
		opt = homeOptions{dir: args[1], publish: args[0] != "-bridge-homes", runtime: args[0] == "-bridge-runtime"}
		args = args[2:]
	}
	tools, err := storedToolset(args)
	return opt, tools, err
}

type heartbeatHomes struct {
	homeOptions
	tree interface {
		Current() bool
		Publish(string, json.RawMessage) error
		Close() error
	}
	modes   *wxbridge.ModeTree
	users   map[string]string
	retired map[string]bool
	// The previous allocation's observation must not reappear when a
	// retired username is reused before the first tick in the new route.
	written map[string]publishedHeartbeat
}

type publishedHeartbeat struct {
	allocation uint32
	raw        json.RawMessage
}

func (z *zoneSession) attachHomes(o homeOptions) error {
	if o.dir == "" {
		return nil
	}
	h := &heartbeatHomes{homeOptions: o, written: make(map[string]publishedHeartbeat)}
	if o.runtime {
		tree, err := wxbridge.OpenModeTree(o.dir)
		if err != nil {
			return err
		}
		h.tree, h.modes, h.users = tree, tree, make(map[string]string)
		h.retired = make(map[string]bool)
		h.dir = filepath.Join(o.dir, "home")
		if err := z.restoreModeTree(h); err != nil {
			tree.Close()
			return err
		}
	} else {
		tree, err := wxbridge.OpenHeartbeatTree(o.dir, o.publish)
		if err != nil {
			return err
		}
		h.tree = tree
	}
	z.homes = h
	// Rebuild only committed observations. Replay never touches disk here.
	if !z.publishHeartbeats() {
		h.tree.Close()
		z.homes = nil
		return wxbridge.ErrStoreUnsafe
	}
	return nil
}

// Call after a durable commit. A failed mirror must not lose an already
// committed job receipt or cause another execution. Retry on the next write.
func (z *zoneSession) publishHeartbeats() bool {
	h := z.homes
	if h == nil || !h.publish {
		return true
	}
	ok := true
	for _, c := range z.manager.List() {
		r := z.routes[c.ID]
		if c.Role != workspace.Comm || c.State == "destroyed" || r == nil {
			continue
		}
		raw := r.loop.monitor.read(z.now)
		if raw == nil {
			continue
		}
		prev := h.written[c.User]
		if prev.allocation == r.allocation && bytes.Equal(raw, prev.raw) {
			continue
		}
		if !workspace.ValidHomeName(c.User) || h.tree.Publish(c.User, raw) != nil {
			ok = false
			continue
		}
		h.written[c.User] = publishedHeartbeat{r.allocation, raw}
	}
	return ok
}

// No synthetic component defaults and no updatedAt refresh. The command
// can read stopped homes. The panel decides separately which cards to show.
func (z *zoneSession) lastHeartbeat(c workspace.Record) []byte {
	r := z.routes[c.ID]
	h := z.homes
	if h == nil {
		if r != nil {
			return r.loop.monitor.read(z.now)
		}
		return nil
	}
	if h.publish {
		if prev, ok := h.written[c.User]; ok && (r == nil || r.allocation != prev.allocation) {
			return nil
		}
	}
	if !h.tree.Current() {
		return []byte{}
	}
	raw, err := workspace.ReadBridgeHome(h.dir, c.User)
	if errors.Is(err, workspace.ErrHomeMissing) {
		return nil
	}
	if err != nil || !h.tree.Current() {
		return []byte{}
	}
	return raw
}

// JSONL queries use fresh reads. HTTP applies the original list/detail
// cache separately. Never include live status in a replayed operation.
func (z *zoneSession) projectHomeQuery(q zoneInput, reply row) {
	if z.homes == nil || reply["ok"] != true || q.Op != "panel-api" || q.API == nil || q.API.Method != "GET" {
		return
	}
	const prefix = "/api/workspaces"
	card := func(item row) {
		id, _ := item["id"].(string)
		c, ok := z.manager.Get(id)
		if !ok || c.Role != workspace.Comm || c.State != "running" {
			return
		}
		item["wxbridge"] = z.manager.PanelBridgeStatus(id, z.lastHeartbeat(c), z.now.Unix())
	}
	if q.API.Path == prefix {
		items, _ := reply["data"].([]row)
		for _, item := range items {
			card(item)
		}
	} else if id, ok := strings.CutPrefix(q.API.Path, prefix+"/"); ok && !strings.Contains(id, "/") {
		item, _ := reply["data"].(row)
		card(item)
	}
}
