package station

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"path"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	ConfirmFileBytes = 100_000_000
	MaxVMFileBytes   = 8 << 30
)

var copyID = regexp.MustCompile("^[a-f0-9]{32}$")
var deviceName = regexp.MustCompile("^(CON|PRN|AUX|NUL|CONIN[$]|CONOUT[$]|(COM|LPT)[0-9¹²³])$")

func ValidSharedName(name string) bool {
	if name == "" || len(name) > 255 || !utf8.ValidString(name) || strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return false
	}
	if strings.ContainsAny(name, "<>:\"/\\|?*") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return false
	}
	before, _, _ := strings.Cut(name, ".")
	return !deviceName.MatchString(strings.ToUpper(strings.TrimRight(before, " ")))
}

func ValidSharedPath(p string) bool {
	if len(p) > 1024 {
		return false
	}
	parts := strings.Split(p, "/")
	if len(parts) < 2 || len(parts) > 32 {
		return false
	}
	switch parts[0] {
	case "素材", "成果", "项目", "工具箱":
	default:
		return false
	}
	for _, name := range parts {
		if !ValidSharedName(name) {
			return false
		}
	}
	return true
}

// GuestFilePath maps the logical Linux home to a relative name. The local
// adapter also keeps its own private marker inaccessible to requests.
func GuestFilePath(p string, put bool) (string, bool) {
	prefix := "get.sized:"
	if put {
		prefix = "put.atomic:8589934592:"
	}
	rel, ok := strings.CutPrefix(p, "/home/dev/")
	if !ok || len(p)+len(prefix) > 1024 || !utf8.ValidString(rel) || strings.ContainsAny(rel, "\x00\\") {
		return "", false
	}
	parts := strings.Split(rel, "/")
	for _, name := range parts {
		if name == "" || name == "." || name == ".." || len(name) > 255 {
			return "", false
		}
	}
	if strings.EqualFold(parts[0], ".wscompute-replay") || strings.EqualFold(parts[0], ".pc") && (parts[0] != ".pc" || put || len(parts) < 4 || parts[1] != "sync" || parts[2] != "盖掉之前") {
		return "", false
	}
	return rel, true
}

func DecodeFileRequest(kind string, body []byte) (VMFileRequest, error) {
	var q VMFileRequest
	bad := errors.New("文件复制参数无效")
	if !json.Valid(body) || !utf8.Valid(body) {
		return q, bad
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if kind == "vm.files.cancel" {
		var id struct {
			ID string `json:"id"`
		}
		if dec.Decode(&id) != nil || !copyID.MatchString(id.ID) {
			return q, bad
		}
		q.ID = id.ID
		return q, nil
	}
	put := kind == "vm.files.put"
	if !put && kind != "vm.files.get" || dec.Decode(&q) != nil || !copyID.MatchString(q.ID) {
		return q, bad
	}
	if put && !ValidSharedPath(q.Path) || !put && q.Path != "" {
		return q, bad
	}
	if _, ok := GuestFilePath(q.Guest, put); !ok {
		return q, bad
	}
	return q, nil
}

func CheckFileSize(n int64, yes bool) (string, error) {
	if n < 0 || n > MaxVMFileBytes {
		return "size", errors.New("单个虚拟机文件最多 8 GiB")
	}
	if !yes && n > ConfirmFileBytes {
		return "confirm", errors.New("文件超过 100 MB，确认需要复制时加 --yes")
	}
	return "", nil
}

// VMResultName uses the Windows station's 220-byte UTF-8 budget before
// reserving room for a possible collision suffix.
func VMResultName(guest string) (string, bool) {
	base := path.Base(guest)
	name := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || strings.ContainsRune("<>:\"/\\|?*", r) {
			return '_'
		}
		return r
	}, base)
	for len(name) > 220 {
		_, n := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-n]
	}
	name = strings.TrimRight(name, ". ")
	if name == "" {
		name = "文件"
	}
	if !ValidSharedName(name) {
		name = "_" + name
	}
	return name, name != base
}

// vmGetFile uses the first 12 characters of rand.Text before the extension.
func ResultCandidate(name string, index int) string {
	if index == 0 {
		return name
	}
	ext := path.Ext(name)
	return strings.TrimSuffix(name, ext) + "-" + rand.Text()[:12] + ext
}
