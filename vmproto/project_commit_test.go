package vmproto

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestProjectCommitReply(t *testing.T) {
	const prefix = "/home/dev/.pc/sync/盖掉之前/"
	dir := prefix + "20260101T011203Z-" + strings.Repeat("a", 32)
	for _, tc := range []struct{ name, raw, backup string }{
		{"empty", "  { }\n", ""},
		{"backup", `{"backup_dir":"` + dir + `"}`, dir},
		{"legacy", `{"done":true}`, ""},
		{"legacy_backup", `{"backup_dir":"` + dir + `","done":true}`, dir},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := DecodeProjectCommitReply([]byte(tc.raw))
			if err != nil || !r.Done || r.BackupDir != tc.backup || r.Items != nil || r.Next != 0 || r.Size != 0 {
				t.Fatalf("unexpected local acknowledgement %+v, %v", r, err)
			}
		})
	}
	for name, raw := range map[string]string{
		"missing": "", "space": " ", "null": "null", "empty_string": `""`, "array": "[]",
		"scalar": "1", "truncated": "{", "second_object": "{} {}", "trailing": "{}x",
		"utf8":  "{\"backup_dir\":\"" + prefix + "\xff\"}",
		"false": `{"done":false}`, "null_done": `{"done":null}`, "numeric": `{"done":1}`,
		"string": `{"done":"true"}`, "nested": `{"done":{"done":true}}`,
		"duplicate": `{"done":true,"done":true}`, "escaped": `{"d\u006fne":false,"done":true}`,
		"alias": `{"Done":true}`, "dir_alias": `{"BACKUP_DIR":""}`,
		"null_dir": `{"backup_dir":null}`, "empty_dir": `{"backup_dir":""}`, "dir_type": `{"backup_dir":[]}`,
		"duplicate_dir": `{"backup_dir":"` + dir + `","backup_dir":"` + dir + `"}`,
		"status":        `{"done":true,"status":"failed"}`, "error": `{"code":"sync_expired"}`,
		"items": `{"items":[]}`, "offset": `{"next":0}`, "size": `{"done":true,"size":0}`,
		"mixed":   `{"backup_dir":"` + dir + `","done":false}`,
		"unknown": `{"unexpected":true}`,
	} {
		t.Run("reject_"+name, func(t *testing.T) {
			if r, err := DecodeProjectCommitReply([]byte(raw)); err == nil || r.Done || r.BackupDir != "" {
				t.Fatalf("unconfirmed body %q accepted as %+v", raw, r)
			}
		})
	}
	for name, path := range map[string]string{
		"prefix_only": prefix, "root": "/home/dev/项目/other",
		"adjacent": "/home/dev/.pc/sync/盖掉之前另一个/dir", "traversal": prefix + "../dir",
		"absolute": prefix + "/tmp", "dot": prefix + "./dir", "zero": prefix + "a\x00b",
		"private": prefix + ".config", "long": prefix + strings.Repeat("甲", 86),
	} {
		t.Run("reject_path_"+name, func(t *testing.T) {
			raw, err := json.Marshal(map[string]string{"backup_dir": path})
			if err != nil {
				t.Fatal(err)
			}
			if r, err := DecodeProjectCommitReply(raw); err == nil || r.Done || r.BackupDir != "" {
				t.Fatalf("invalid backup path %q accepted as %+v", path, r)
			}
		})
	}
}
