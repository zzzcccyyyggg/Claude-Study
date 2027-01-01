package station

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"
)

const (
	InlineBytes  = 256 << 10
	ListLimit    = 2000
	UsageLimit   = 200000
	RemovalLimit = 100000
	// The local reconstruction carries a block over a bounded JSON-only
	// fixture link. This is independent of the original 8 MiB PC block size.
	FileFrame = 384 << 10
)

// MarshalJSON keeps the generated Entry encoding intact outside an ls
// response. In an ls response the archived Python pc skips a regular
// file with no size, so spell out zero only for an empty regular file.
func (r LsReply) MarshalJSON() ([]byte, error) {
	type wireReply LsReply
	type listingEntry struct {
		Entry
		Size *int64 `json:"size,omitempty"`
	}
	for _, e := range r.Entries {
		if e.Size != 0 || e.Dir || e.Other {
			continue
		}
		entries := make([]listingEntry, len(r.Entries))
		for i, v := range r.Entries {
			entries[i].Entry = v
			if v.Size != 0 || !v.Dir && !v.Other {
				entries[i].Size = &r.Entries[i].Size
			}
		}
		return json.Marshal(struct {
			wireReply
			Entries []listingEntry `json:"entries"`
		}{wireReply(r), entries})
	}
	return json.Marshal(wireReply(r))
}

func DecodeStrict(body []byte, out any) error {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '{' || !utf8.Valid(trimmed) || !json.Valid(trimmed) {
		return errors.New("请求看不懂")
	}
	d := json.NewDecoder(bytes.NewReader(trimmed))
	d.DisallowUnknownFields()
	return d.Decode(out)
}

// CleanRel accepts the logical station root and relative names only. No
// normalization is allowed to turn traversal components into a valid path.
func CleanRel(raw string) (string, error) {
	if raw == "" || raw == "." {
		return "", nil
	}
	bad := errors.New("算力站路径无效")
	if len(raw) > 1024 || raw[0] == '/' {
		return "", bad
	}
	s := strings.TrimSuffix(raw, "/")
	items := strings.Split(s, "/")
	if len(items) > 32 {
		return "", bad
	}
	for _, v := range items {
		if !ValidSharedName(v) || InternalLeaf(v) {
			return "", bad
		}
	}
	return s, nil
}
func Protected(rel string) bool {
	if rel == "" {
		return true
	}
	for _, v := range []string{"素材", "成果", "项目", "工具箱"} {
		if strings.EqualFold(rel, v) {
			return true
		}
	}
	return false
}
func InternalLeaf(s string) bool {
	return strings.HasSuffix(s, ".传输中") || strings.HasPrefix(s, ".result-") && strings.HasSuffix(s, ".tmp")
}

// FileSlice is private to the in-memory test guest. The public PC transfer
// still uses chunk/want/commit/sum with independent data connections.
type FileSlice struct {
	Xfer   string `json:"xfer"`
	Op     string `json:"op"`
	Index  int    `json:"index,omitempty"`
	Offset int64  `json:"offset,omitempty"`
	Data   []byte `json:"data,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
}

func FolderBlocks(n int64) int {
	if n <= 0 {
		return 0
	}
	return int(1 + (n-1)/ChunkSize)
}
func FolderChunk(n int64, i int) int {
	if i < 0 || i >= FolderBlocks(n) {
		return 0
	}
	return int(min(int64(ChunkSize), n-int64(i)*ChunkSize))
}

// DoneRanges uses inclusive endpoints, matching the original PC client.
func DoneRanges(done []bool) [][2]int {
	var out [][2]int
	for i := 0; i < len(done); i++ {
		if !done[i] {
			continue
		}
		first := i
		for i+1 < len(done) && done[i+1] {
			i++
		}
		out = append(out, [2]int{first, i})
	}
	return out
}
func ExpandRanges(ranges [][2]int, done []bool) error {
	last := -1
	for _, v := range ranges {
		if v[0] <= last || v[1] < v[0] || v[1] >= len(done) {
			return errors.New("分块记录无效")
		}
		for i := v[0]; i <= v[1]; i++ {
			done[i] = true
		}
		last = v[1]
	}
	return nil
}
