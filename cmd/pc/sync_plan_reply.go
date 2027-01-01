package main

import (
	"bytes"
	"encoding/json"
	"errors"

	"wscompute/vmproto"
)

var errSyncPlanPage = errors.New("算力站回复的同步分页不对")

// The station uses omitempty. An empty final page can be {"done":true},
// and a non-final page can omit done. Explicit null is not an omitted value.
// Check a whole page before exposing any of its items to the transaction.
func decodeSyncPlanReply(raw []byte, offset int64) (vmproto.ProjectSyncResult, error) {
	fields, clean := exactPCFields(raw, "items", "next", "done", "size", "backup_dir")
	optional := func(key string, dst any) bool {
		v, present := fields[key]
		return !present || !bytes.Equal(bytes.TrimSpace(v), []byte("null")) && json.Unmarshal(v, dst) == nil
	}
	var page vmproto.ProjectSyncResult
	var items []json.RawMessage
	if !clean || !optional("items", &items) || !optional("next", &page.Next) || !optional("done", &page.Done) ||
		!optional("size", &page.Size) || !optional("backup_dir", &page.BackupDir) ||
		len(items) > vmproto.MaxSyncPage || offset < 0 || offset > 3*vmproto.MaxSyncEntries ||
		page.Next != offset+int64(len(items)) || page.Next > 3*vmproto.MaxSyncEntries || !page.Done && len(items) == 0 {
		return vmproto.ProjectSyncResult{}, errSyncPlanPage
	}
	for _, item := range items {
		f, clean := exactPCFields(item, "kind", "value")
		var v vmproto.ProjectSyncItem
		if !clean || len(f) != 2 || json.Unmarshal(item, &v) != nil || v.Kind == "" || v.Value == "" {
			return vmproto.ProjectSyncResult{}, errors.New("同步计划条目无效")
		}
		page.Items = append(page.Items, v)
	}
	return page, nil
}
