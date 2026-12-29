package station

import (
	"crypto/sha256"
	"fmt"
	"io"
	"strings"
	"wscompute/proto"
)

// ToolPin keeps the PC archive and the Windows file separate. Models
// distributed as raw files may have identical archive and member digests.
type ToolPin struct {
	ID, File      string
	Size          int64
	SHA256        string
	ArchiveSize   int64
	ArchiveSHA256 string
}

func (p ToolPin) Matches(q proto.PutReq) bool {
	return p.ID != "" && q.Tool == p.ID && q.Path == p.File && q.Size == p.Size && q.Sha256 == p.SHA256 && !q.Force
}
func (p ToolPin) Verify(r io.Reader, archive bool) bool {
	size, expected := p.Size, p.SHA256
	if archive {
		size, expected = p.ArchiveSize, p.ArchiveSHA256
	}
	if size <= 0 || size > 1<<30 || len(expected) != 64 {
		return false
	}
	h := sha256.New()
	n, e := io.Copy(h, io.LimitReader(r, size+1))
	return e == nil && n == size && fmt.Sprintf("%x", h.Sum(nil)) == expected
}
func LookupTool(id string) (ToolPin, bool) {
	for _, p := range fixedTools {
		if id == p.ID {
			return p, true
		}
	}
	return ToolPin{}, false
}

// Windows amd64 is selected explicitly. No downloaded program is executed.
func ToolPlan(task string, avx2 bool) []ToolPin {
	var out []ToolPin
	for _, file := range taskTools[task] {
		for _, p := range fixedTools {
			if p.File != file || file == "whisper-cli.exe" && strings.Contains(p.ID, "-avx2-") != avx2 {
				continue
			}
			out = append(out, p)
			break
		}
	}
	return out
}
func MissingTools(task string, avx2 bool, verified map[string]string) []ToolPin {
	var result []ToolPin
	for _, p := range ToolPlan(task, avx2) {
		if verified[p.ID] != p.SHA256 {
			result = append(result, p)
		}
	}
	return result
}
