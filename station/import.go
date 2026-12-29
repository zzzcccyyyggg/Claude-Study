package station

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/url"
	"path"
	"strings"
	"sync"
)

// VMArchive describes one exact, trusted ZIP. Only the caller creating the
// fixture supplies the pins. Neither the query nor the archive can supply them.
type VMArchive struct {
	Name    string
	Size    int64
	SHA256  string
	Members []VMAsset
}

// VMImporter belongs to one panel. The cache contains private copies, with no
// paths, installers, downloads or Windows system directories involved.
type VMImporter struct {
	Archives []VMArchive
	mu       sync.Mutex
	cached   map[string][]byte
}

func validVMMember(name string) bool {
	for _, part := range strings.Split(name, "/") {
		if !ValidSharedName(part) {
			return false
		}
	}
	return true
}

// FixtureVMArchive creates a reproducible ZIP from inert test assets. The
// returned manifest has only names, sizes and hashes, never candidate data.
func FixtureVMArchive(name string, members []VMAsset) (VMArchive, []byte, error) {
	if !ValidSharedName(name) || !strings.HasSuffix(name, ".zip") || !checkedAssets(members, members) {
		return VMArchive{}, nil, errors.New("invalid fixture archive")
	}
	var data bytes.Buffer
	w := zip.NewWriter(&data)
	pins := make([]VMAsset, 0, len(members))
	for _, member := range members {
		if !validVMMember(member.Name) {
			return VMArchive{}, nil, errors.New("invalid fixture member")
		}
		f, e := w.CreateHeader(&zip.FileHeader{Name: member.Name, Method: zip.Store})
		if e != nil {
			return VMArchive{}, nil, e
		}
		if _, e = f.Write(member.Data); e != nil {
			return VMArchive{}, nil, e
		}
		member.Data = nil
		pins = append(pins, member)
	}
	if e := w.Close(); e != nil {
		return VMArchive{}, nil, e
	}
	a := VMArchive{Name: name, Size: int64(data.Len()), SHA256: fmt.Sprintf("%x", sha256.Sum256(data.Bytes())), Members: pins}
	return a, data.Bytes(), nil
}

func (a VMArchive) match(data []byte) bool {
	if int64(len(data)) != a.Size || a.Size <= 0 {
		return false
	}
	sum := sha256.Sum256(data)
	return strings.EqualFold(hex.EncodeToString(sum[:]), a.SHA256)
}

func (i *VMImporter) Handle(m *Maintenance, method, target string, data []byte) VMUIReply {
	return i.Import(m, method, target, "application/octet-stream", data)
}

// Import receives one raw POST body. Successful import confirms only that the
// exact versioned archive reached the cache. Verification is a separate call.
func (i *VMImporter) Import(m *Maintenance, method, target, contentType string, data []byte) VMUIReply {
	route, query, _ := strings.Cut(target, "?")
	if route != "/api/vm/import-package" {
		return uiError(404, "没有这个操作")
	}
	if method != "POST" {
		r := uiError(405, "请求方式不正确")
		r.Header["Allow"] = "POST"
		return r
	}
	media, _, e := mime.ParseMediaType(contentType)
	if e != nil || media != "application/octet-stream" {
		return uiError(415, "请选择本机 ZIP 文件")
	}
	params, e := url.ParseQuery(query)
	name := params.Get("name")
	invalid := uiError(400, "请选择下方所列版本的原始 ZIP")
	if e != nil || len(params) != 1 || len(params["name"]) != 1 || !ValidSharedName(name) || !strings.HasSuffix(name, ".zip") {
		return invalid
	}
	var selected *VMArchive
	for n := range i.Archives {
		if i.Archives[n].Name == name {
			if selected != nil {
				return invalid
			}
			selected = &i.Archives[n]
		}
	}
	if selected == nil {
		return invalid
	}
	if selected.Size != int64(len(data)) || selected.Size <= 0 {
		return uiError(400, "文件大小与当前版本不符，请选择原始 ZIP")
	}
	if m.Verifying || !i.mu.TryLock() {
		return uiError(409, "另一项系统文件操作正在进行，请稍后重试")
	}
	defer i.mu.Unlock()
	candidate := bytes.Clone(data)
	if !selected.match(candidate) {
		return uiError(409, "下载包 SHA-256 不符")
	}
	if i.cached == nil {
		i.cached = make(map[string][]byte)
	}
	i.cached[name] = candidate
	return uiJSON(map[string]bool{"ok": true})
}

var badVMMember = errors.New("下载包包含清单以外的内容")

func (a VMArchive) unpack(data []byte) ([]VMAsset, error) {
	if !a.match(data) {
		return nil, fmt.Errorf("还需要选择完整的 %s", a.Name)
	}
	src, e := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if e != nil {
		return nil, errors.New("请选择本机 ZIP 文件")
	}
	pins := make(map[string]VMAsset)
	dirs := make(map[string]bool)
	for _, pin := range a.Members {
		if _, dup := pins[pin.Name]; dup || pin.Size <= 0 || !validVMMember(pin.Name) {
			return nil, badVMMember
		}
		pins[pin.Name] = pin
		if dir := path.Dir(pin.Name); dir != "." {
			dirs[dir+"/"] = true
		}
	}
	out := make([]VMAsset, 0, len(pins))
	for _, entry := range src.File {
		if entry.Mode().Type() == fs.ModeDir && dirs[entry.Name] && entry.UncompressedSize64 == 0 && entry.Flags&1 == 0 {
			delete(dirs, entry.Name)
			continue
		}
		pin, ok := pins[entry.Name]
		if !ok || !entry.Mode().IsRegular() || entry.Flags&1 != 0 || entry.UncompressedSize64 != uint64(pin.Size) {
			return nil, badVMMember
		}
		delete(pins, entry.Name)
		f, e := entry.Open()
		if e != nil {
			return nil, badVMMember
		}
		// The limit is derived from the preconfigured asset, never from ZIP input.
		// Read through EOF so the ZIP reader also checks CRC and decompressed size.
		b, re := io.ReadAll(io.LimitReader(f, pin.Size+1))
		ce := f.Close()
		if re != nil || ce != nil || int64(len(b)) != pin.Size {
			return nil, badVMMember
		}
		pin.Data = b
		out = append(out, pin)
	}
	if len(pins) != 0 || len(out) == 0 {
		return nil, errors.New("下载包缺少系统文件")
	}
	if !checkedAssets(out, a.Members) {
		return nil, errors.New("下载包内的文件 SHA-256 不符")
	}
	return out, nil
}

// Stage validates the whole set before replacing the in-memory repair
// candidate. It cannot install a release or mutate the active work disk.
func (i *VMImporter) Stage(m *Maintenance) error {
	if m.Verifying || !i.mu.TryLock() {
		return errors.New("系统文件正在核对")
	}
	defer i.mu.Unlock()
	return i.stage(m)
}
func (i *VMImporter) stage(m *Maintenance) error {
	if checkedAssets(m.Installed, m.Installed) {
		return nil
	}
	var out []VMAsset
	names := map[string]int{}
	for _, a := range i.Archives {
		for _, member := range a.Members {
			names[member.Name]++
		}
	}
	installed := map[string]VMAsset{}
	for _, item := range m.Installed {
		installed[item.Name] = item
	}
	for _, a := range i.Archives {
		// Releases have separate roots. Only a missing or damaged release
		// needs its ZIP. A healthy peer release can stay in place.
		assetName := func(name string) string {
			if names[name] > 1 {
				return a.Name + "/" + name
			}
			return name
		}
		files := make([]VMAsset, 0, len(a.Members))
		for _, pin := range a.Members {
			pin.Data = installed[assetName(pin.Name)].Data
			files = append(files, pin)
		}
		if checkedAssets(files, a.Members) {
			for j := range files {
				files[j].Data = bytes.Clone(files[j].Data)
			}
		} else {
			var e error
			files, e = a.unpack(i.cached[a.Name])
			if e != nil {
				return e
			}
		}
		for _, f := range files {
			// The two releases can both contain BUILDINFO.txt and SHA256SUMS.
			// Disambiguate those names when flattening the separate release roots.
			f.Name = assetName(f.Name)
			out = append(out, f)
		}
	}
	expected := m.Installed
	if len(expected) == 0 {
		expected = out
	}
	if !checkedAssets(out, expected) {
		return errors.New("系统文件尚未就绪")
	}
	m.Repair = out
	return nil
}

// Verify handles POST /api/vm/verify after the owner has selected ZIPs.
// Fall back to the existing maintenance path for a clean install or channel.
func (i *VMImporter) Verify(m *Maintenance, ui *VMUI, body []byte) VMUIReply {
	var local bool
	if !uiObject(body, map[string]any{"local_only": &local}) {
		return uiError(400, "核对请求无效")
	}
	if m.Verifying || !i.mu.TryLock() {
		return uiError(409, "系统文件正在核对")
	}
	defer i.mu.Unlock()
	if len(i.cached) > 0 || (local && len(i.Archives) > 0 && len(m.Repair) == 0) {
		if e := i.stage(m); e != nil && local {
			return uiError(409, e.Error())
		}
	}
	return m.verify(ui, body)
}
