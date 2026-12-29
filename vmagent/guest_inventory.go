package vmagent

import (
	"io"
	"os"
	"slices"
	"strings"
	"time"
	"wscompute/vmproto"
)

const restoreMarker = "apt-restored"

// This only reads a tiny marker under .pc/offline-tools. No calls to apt or
// the host package database. A fresh retry defers even a failed state read.
func (j *LocalJobs) needsToolRestore(now time.Time) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	r, e := j.toolDir()
	if e != nil {
		return true
	}
	defer r.Close()
	var restored bool
	info, e := r.Lstat(restoreMarker)
	if e == nil {
		if !info.Mode().IsRegular() || info.Size() > 5 {
			return true
		}
		fp, e := r.Open(restoreMarker)
		if e != nil {
			return true
		}
		current, e := fp.Stat()
		if e != nil || !os.SameFile(info, current) {
			fp.Close()
			return true
		}
		b, e := io.ReadAll(io.LimitReader(fp, 6))
		fp.Close()
		if e != nil {
			return true
		}
		if string(b) == "retry" && now.Sub(info.ModTime()) < time.Minute {
			return false
		}
		restored = string(b) == "ok"
	} else if !os.IsNotExist(e) {
		return true
	}
	t, e := readReceipts(r)
	return e != nil || t.Apt.Removing != "" || len(t.Apt.Pending) > 0 || len(t.Apt.Packages) > 0 && !restored
}
func (j *LocalJobs) readToolState() (toolReceipts, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	r, e := j.toolDir()
	if e != nil {
		return toolReceipts{}, e
	}
	defer r.Close()
	return readReceipts(r)
}
func (t toolReceipts) inventory(after string) vmproto.ToolInventoryPage {
	// Fields in the image are from dpkg and the guest's base package list.
	// This replay instead uses validated installed, pending and base fixtures.
	items := make([]vmproto.ToolInventoryItem, 0, len(t.Tools)+len(t.Apt.Packages)+len(t.Apt.Pending))
	for _, p := range t.Tools {
		items = append(items, vmproto.ToolInventoryItem{Kind: "fixed", Name: p.ID, Installed: true})
	}
	apt := map[string]bool{}
	for _, p := range t.Apt.Pending {
		apt[p] = false
	}
	for _, p := range t.Apt.Packages {
		apt[p] = true
	}
	base := map[string]bool{}
	for _, p := range t.Base {
		base[p] = true
	}
	for p, installed := range apt {
		items = append(items, vmproto.ToolInventoryItem{Kind: "apt", Name: p, Installed: installed, Base: base[p]})
	}
	key := func(i vmproto.ToolInventoryItem) string { return i.Kind + "/" + i.Name }
	slices.SortFunc(items, func(a, b vmproto.ToolInventoryItem) int { return strings.Compare(key(a), key(b)) })
	for len(items) > 0 && key(items[0]) <= after {
		items = items[1:]
	}
	return vmproto.ToolInventoryPage{Items: items[:min(64, len(items))], More: len(items) > 64}
}
func (t toolReceipts) failures() vmproto.ToolchainFailures {
	return vmproto.ToolchainFailures{Packages: slices.Clone(t.Apt.Failed[:min(32, len(t.Apt.Failed))]), More: len(t.Apt.Failed) > 32}
}
