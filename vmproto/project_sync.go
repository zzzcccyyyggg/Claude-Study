package vmproto

import (
	"errors"
	"fmt"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	MaxSyncPage    = 24
	MaxSyncEntries = 200000
	MaxSyncTotal   = 10 << 30
	MaxSyncFile    = 2 << 30
	MaxSyncInline  = 192 << 10
)

func lowerHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < n; i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'f' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}
func private(s string) bool {
	switch strings.ToLower(s) {
	case ".aws", ".ssh", ".gnupg", ".kube", ".credentials.json", ".azure", ".codex", ".claude", ".config":
		return true
	}
	return false
}
func ValidSyncProject(name string) bool {
	if len(name) == 0 || len(name) > 255 || name == "." || name == ".." || strings.EqualFold(name, ".pc") || private(name) {
		return false
	}
	for _, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("-_.", c) || unicode.Is(unicode.Han, c)) {
			return false
		}
	}
	return true
}
func syncText(s string) bool {
	return s != "" && len(s) <= 4096 && utf8.ValidString(s) && !strings.ContainsRune(s, 0) && !path.IsAbs(s)
}
func syncPath(p string) bool {
	if !syncText(p) || p == "." || p == ".." || strings.HasPrefix(p, "../") || path.Clean(p) != p {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if len(part) > 255 || private(part) {
			return false
		}
	}
	return true
}

func (e ProjectSyncEntry) Validate() error {
	if !syncPath(e.Path) {
		return fmt.Errorf("不可同步的路径 %q", e.Path)
	}
	switch e.Kind {
	case "file":
		if lowerHex(e.Hash, 64) && e.Size >= 0 && e.Size <= MaxSyncFile && e.Target == "" {
			return nil
		}
	case "dir":
		if e.Size == 0 && !e.Exec && e.Hash == "" && e.Target == "" {
			return nil
		}
	case "link":
		if e.Size == 0 && !e.Exec && e.Hash == "" && syncText(e.Target) {
			for _, part := range strings.Split(e.Target, "/") {
				if private(part) || len(part) > 255 {
					return fmt.Errorf("不可同步的链接 %q", e.Path)
				}
			}
			resolved := path.Join(path.Dir(e.Path), e.Target)
			if resolved == "." || syncPath(resolved) {
				return nil
			}
		}
		return fmt.Errorf("不可同步的链接 %q", e.Path)
	}
	return fmt.Errorf("项目清单条目无效 %q", e.Path)
}

func (q ProjectSyncRequest) Validate() error {
	if !ValidSyncProject(q.Project) || !lowerHex(q.ID, 32) || q.Offset < 0 {
		return errors.New("项目名、同步编号或偏移无效")
	}
	if q.Op != "blob" && (len(q.Data) != 0 || q.Final) || q.Op != "blob" && q.Op != "want" && q.Hash != "" ||
		q.Op != "manifest" && len(q.Entries) != 0 || q.Offset != 0 && q.Op != "manifest" && q.Op != "blob" && q.Op != "plan" {
		return errors.New("同步请求含多余字段")
	}
	switch q.Op {
	case "begin", "commit", "abort":
		return nil
	case "want":
		if lowerHex(q.Hash, 64) {
			return nil
		}
	case "plan":
		if q.Offset <= 3*MaxSyncEntries {
			return nil
		}
	case "blob":
		if lowerHex(q.Hash, 64) && len(q.Data) <= MaxSyncInline && q.Offset <= MaxSyncFile-int64(len(q.Data)) && (len(q.Data) != 0 || q.Final) {
			return nil
		}
	case "manifest":
		if n := len(q.Entries); n > 0 && n <= MaxSyncPage && q.Offset <= MaxSyncEntries-int64(n) {
			for _, e := range q.Entries {
				if err := e.Validate(); err != nil {
					return err
				}
			}
			return nil
		}
	}
	return errors.New("同步操作、分页或内容块无效")
}
