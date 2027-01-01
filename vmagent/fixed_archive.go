package vmagent

import (
	"archive/zip"
	"context"
	"encoding/binary"
	"io"
	"os"
	"path"
	"strings"
	"unicode/utf8"
	"wscompute/station"
)

const maxEntries = 2048

// A packed member must still fit below 成果/unpacked-<26-byte job ID>/.
// Apply this allowance to the logical member, never to a staged input path.
const zipRootBytes = len("成果/unpacked-") + 26 + len("/")

type member struct {
	name          string
	dir, explicit bool
}
type layout map[string]member

func (l layout) add(raw string, dir bool) error {
	if !utf8.ValidString(raw) || raw == "" || strings.HasPrefix(raw, "/") || strings.Contains(raw, "\\") {
		return errArchive
	}
	name := raw
	if dir {
		name = strings.TrimSuffix(name, "/")
	}
	if clean, e := station.CleanRel(name); e != nil || clean == "" || clean != name {
		return errArchive
	}
	parts := strings.Split(name, "/")
	if len(parts)+2 > 32 || len(name)+zipRootBytes > 1024 {
		return errArchive
	}
	for i := range parts {
		p := strings.Join(parts[:i+1], "/")
		key := strings.ToUpper(p)
		last := i == len(parts)-1
		old, seen := l[key]
		if seen && (old.name != p || !old.dir || last && (!dir || old.explicit)) {
			return errArchive
		}
		if !seen || last {
			l[key] = member{p, !last || dir, last}
		}
		if len(l) > maxEntries {
			return errArchive
		}
	}
	return nil
}

// ValidateZIPMembers checks the logical source names after any private
// staging prefix has been removed. It neither reads files nor grants access.
func ValidateZIPMembers(logical []string) error {
	_, err := memberNames(logical)
	return err
}

func memberNames(files []string) ([]string, error) {
	if len(files) == 0 || len(files) > 64 {
		return nil, errArchive
	}
	for _, name := range files {
		if clean, err := station.CleanRel(name); err != nil || clean == "" || clean != name {
			return nil, errArchive
		}
	}
	prefix := path.Dir(files[0])
	for _, name := range files[1:] {
		for prefix != "." && !strings.HasPrefix(name, prefix+"/") {
			prefix = path.Dir(prefix)
		}
	}
	out := make([]string, len(files))
	l := layout{}
	for i, name := range files {
		out[i] = strings.TrimPrefix(name, prefix+"/")
		if err := l.add(out[i], false); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (f *FolderService) archiveNames(files []string) ([]string, error) {
	display := files
	if f.ArchivePath != nil {
		display = make([]string, len(files))
		for i, name := range files {
			display[i] = f.ArchivePath(name)
		}
	}
	return memberNames(display)
}

func (f *FolderService) pack(ctx context.Context, w io.Writer, files, names []string) error {
	z := zip.NewWriter(w)
	remaining := int64(archiveLimit)
	for i, src := range files {
		if e := ctx.Err(); e != nil {
			return e
		}
		fd, st, e := f.input(src, remaining)
		if e != nil {
			return e
		}
		remaining -= st.Size()
		// The original writes the DOS epoch directly. Setting Modified would
		// also write extended timestamps into both ZIP headers.
		dst, e := z.CreateHeader(&zip.FileHeader{Name: names[i], Method: zip.Deflate, ModifiedDate: 0x21})
		if e == nil {
			_, e = io.CopyN(&taskWriter{ctx: ctx, w: dst, max: st.Size()}, fd, st.Size())
		}
		if closeErr := checkedClose(fd, st); e == nil {
			e = closeErr
		}
		if e != nil {
			return e
		}
	}
	return z.Close()
}

// Bound central directory allocations before passing the reader to archive/zip.
// Accept ordinary single-disk ZIPs only. No ZIP64, encrypted entries or links.
func zipEntries(in *os.File, size int64) ([]*zip.File, int64, error) {
	if size < 22 || size > archiveLimit {
		return nil, 0, errArchive
	}
	tail := make([]byte, min(size, 65535+22))
	if _, e := in.ReadAt(tail, size-int64(len(tail))); e != nil {
		return nil, 0, e
	}
	le := binary.LittleEndian
	count := -1
	for k := len(tail) - 22; k >= 0; k-- {
		h := tail[k:]
		if le.Uint32(h) != 0x06054b50 || int(le.Uint16(h[20:]))+22 != len(h) {
			continue
		}
		count = int(le.Uint16(h[10:]))
		span := int64(le.Uint32(h[12:]))
		off := int64(le.Uint32(h[16:]))
		if le.Uint32(h[4:]) != 0 || int(le.Uint16(h[8:])) != count || count > maxEntries || span > 4<<20 || off+span != size-int64(len(h)) {
			return nil, 0, errArchive
		}
		// Check the true number of members, independent of the declared count.
		dir := make([]byte, span)
		if _, e := in.ReadAt(dir, off); e != nil {
			return nil, 0, errArchive
		}
		for range count {
			if len(dir) < 46 || le.Uint32(dir) != 0x02014b50 || le.Uint16(dir[34:]) != 0 {
				return nil, 0, errArchive
			}
			skip := 46 + int(le.Uint16(dir[28:])) + int(le.Uint16(dir[30:])) + int(le.Uint16(dir[32:]))
			if skip > len(dir) {
				return nil, 0, errArchive
			}
			dir = dir[skip:]
		}
		if len(dir) != 0 {
			return nil, 0, errArchive
		}
		break
	}
	if count < 0 {
		return nil, 0, errArchive
	}
	z, err := zip.NewReader(in, size)
	if err != nil || len(z.File) != count {
		return nil, 0, errArchive
	}
	total := int64(0)
	l := layout{}
	for _, v := range z.File {
		dir := v.Mode().IsDir()
		if v.Flags&1 != 0 || v.NonUTF8 || v.Method != zip.Store && v.Method != zip.Deflate || (!dir && !v.Mode().IsRegular()) || dir && (v.UncompressedSize64 != 0 || v.Mode()&os.ModeSymlink != 0) || l.add(v.Name, dir) != nil {
			return nil, 0, errArchive
		}
		if v.UncompressedSize64 > uint64(archiveLimit-total) {
			return nil, 0, errTooLarge
		}
		total += int64(v.UncompressedSize64)
	}
	return z.File, total, nil
}
func extractOne(ctx context.Context, d *os.Root, v *zip.File) error {
	rel := strings.TrimSuffix(v.Name, "/")
	if v.Mode().IsDir() {
		r, _, e := copyParent(d, rel+"/x", true)
		if e == nil {
			r.Close()
		}
		return e
	}
	r, leaf, e := copyParent(d, rel, true)
	if e != nil {
		return e
	}
	defer r.Close()
	src, e := v.Open()
	if e != nil {
		return errArchive
	}
	defer src.Close()
	dest, e := r.OpenFile(leaf, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	w := &taskWriter{ctx: ctx, w: dest, max: int64(v.UncompressedSize64)}
	_, e = io.Copy(w, src)
	ce := dest.Close()
	if e != nil || w.n != w.max {
		return errArchive
	}
	return ce
}
func (f *FolderService) unpack(ctx context.Context, id, src string) (out station.TaskResult, err error) {
	fd, st, err := f.input(src, archiveLimit)
	if err != nil {
		return out, err
	}
	defer fd.Close()
	entries, total, err := zipEntries(fd, st.Size())
	if err != nil {
		return out, err
	}
	if !f.room(total, nil) {
		return out, errFolderQuota
	}
	rel := "成果/unpacked-" + id
	r, leaf, e := f.resultRoot(rel)
	if e != nil {
		return out, e
	}
	tmp := resultTemp()
	if e = r.Mkdir(tmp, 0700); e != nil {
		r.Close()
		return out, e
	}
	keep := false
	defer func() {
		if !keep {
			r.RemoveAll(tmp)
			r.Close()
		}
	}()
	dir, e := r.OpenRoot(tmp)
	if e != nil {
		return out, e
	}
	defer dir.Close()
	files := 0
	for _, v := range entries {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		if _, e = station.CleanRel(rel + "/" + strings.TrimSuffix(v.Name, "/")); e != nil {
			return out, errArchive
		}
		if e = extractOne(ctx, dir, v); e != nil {
			return out, e
		}
		if !v.Mode().IsDir() {
			files++
		}
	}
	now, e := fd.Stat()
	if e != nil || !unchanged(st, now) {
		return out, errFolderChanged
	}
	out.Unpacked = &station.UnpackedArchive{Path: rel, Files: files, Bytes: total}
	out.Stage(func(ok bool) error {
		defer r.Close()
		if !ok {
			return r.RemoveAll(tmp)
		}
		if _, e := r.Lstat(leaf); !os.IsNotExist(e) {
			r.RemoveAll(tmp)
			return errFolderExists
		}
		if e := r.Rename(tmp, leaf); e != nil {
			r.RemoveAll(tmp)
			return e
		}
		f.account(total)
		return nil
	})
	keep = true
	return out, nil
}
