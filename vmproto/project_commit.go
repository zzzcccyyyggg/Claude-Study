package vmproto

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"
)

// DecodeProjectCommitReply is only for the body of a matched successful
// sync.project commit reply. The guest sends {} or a backup directory. Done
// belongs to plan pages, but older local guests also sent true on commit.
// Mark a validated receipt as complete for local callers, never for forwarding.
func DecodeProjectCommitReply(raw []byte) (ProjectSyncResult, error) {
	invalid := errors.New("同步提交回执无效")
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return ProjectSyncResult{}, invalid
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return ProjectSyncResult{}, invalid
	}
	var backup string
	var legacy bool
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return ProjectSyncResult{}, invalid
		}
		value, err := d.Token()
		if err != nil {
			return ProjectSyncResult{}, invalid
		}
		switch key {
		case "done":
			if legacy || value != true {
				return ProjectSyncResult{}, invalid
			}
			legacy = true
		case "backup_dir":
			dir, ok := value.(string)
			if !ok || backup != "" || !strings.HasPrefix(dir, "/home/dev/.pc/sync/盖掉之前/") ||
				!syncPath(strings.TrimPrefix(dir, "/home/dev/")) {
				return ProjectSyncResult{}, errors.New("算力站回复的备份目录不对")
			}
			backup = dir
		default:
			return ProjectSyncResult{}, invalid
		}
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') {
		return ProjectSyncResult{}, invalid
	}
	return ProjectSyncResult{Done: true, BackupDir: backup}, nil
}
