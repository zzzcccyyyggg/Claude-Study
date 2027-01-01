package vmagent

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"strings"
	"wscompute/station"
)

const archiveLimit = 1 << 30

var (
	errTooLarge = fileFailure("toolarge", "输入或输出超过任务限制")
	errArchive  = fileFailure("archive", "ZIP 内容无效或含不安全的文件名")
	errTable    = fileFailure("csv", "请提供列数一致的 UTF-8 CSV，最多 64 列")
	errImage    = fileFailure("image", "图片无效或尺寸超出限制")
)

type taskWriter struct {
	ctx    context.Context
	w      io.Writer
	max, n int64
}

func (w *taskWriter) Write(p []byte) (int, error) {
	if e := w.ctx.Err(); e != nil {
		return 0, e
	}
	if int64(len(p)) > w.max-w.n {
		return 0, errTooLarge
	}
	n, e := w.w.Write(p)
	w.n += int64(n)
	return n, e
}
func (f *FolderService) input(name string, limit int64) (*os.File, os.FileInfo, error) {
	if f.busy(name) {
		return nil, nil, errFolderBusy
	}
	fd, st, err := f.source(name)
	if err != nil {
		return nil, nil, err
	}
	if st.Size() > limit {
		fd.Close()
		return nil, nil, errTooLarge
	}
	return fd, st, nil
}
func checkedClose(in *os.File, st os.FileInfo) error {
	after, e := in.Stat()
	e = errors.Join(e, in.Close())
	if e != nil || !unchanged(st, after) {
		return errFolderChanged
	}
	return nil
}
func (f *FolderService) resultRoot(rel string) (*os.Root, string, error) {
	if f.busy(rel) {
		return nil, "", errFolderBusy
	}
	r, leaf, err := f.parent(rel, false)
	if err != nil {
		return nil, "", err
	}
	if _, e := r.Lstat(leaf); !os.IsNotExist(e) {
		r.Close()
		return nil, "", errFolderExists
	}
	return r, leaf, nil
}
func resultTemp() string { return ".result-" + strings.ToLower(rand.Text()) + ".tmp" }

// Mutations occur under the exclusive station file lane. Only the final
// link/rename is performed while holding the task queue lock.
func (f *FolderService) stageResult(ctx context.Context, rel string, cap int64, write func(io.Writer) error) (result station.TaskResult, err error) {
	r, leaf, err := f.resultRoot(rel)
	if err != nil {
		return result, err
	}
	tmp := resultTemp()
	fd, err := r.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		r.Close()
		return result, err
	}
	success := false
	defer func() {
		if !success {
			r.Remove(tmp)
			r.Close()
		}
	}()
	if f.quota >= 0 {
		cap = min(cap, max(0, f.quota-f.AddedBytes()))
	}
	w := &taskWriter{ctx: ctx, w: fd, max: cap}
	err = write(w)
	if e := fd.Close(); err == nil {
		err = e
	}
	if err != nil {
		return result, err
	}
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	result.Output = &station.OutputFile{Path: rel, Bytes: w.n}
	result.Stage(func(ok bool) error {
		defer r.Close()
		defer r.Remove(tmp)
		if !ok {
			return nil
		}
		if e := r.Link(tmp, leaf); e != nil {
			return e
		}
		f.account(w.n)
		return nil
	})
	success = true
	return result, nil
}
func (f *FolderService) perform(ctx context.Context, id string, q station.TaskRequest) (result station.TaskResult, err error) {
	a := q.Args
	switch q.Task {
	case "受控程序":
		return f.literalOutput(ctx, q)
	case "自检":
		tmp := resultTemp()
		fd, e := f.parts.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if e != nil {
			return result, e
		}
		defer f.parts.Remove(tmp)
		defer fd.Close()
		if _, e = fd.WriteString(id); e != nil {
			return result, e
		}
		v := make([]byte, len(id))
		if _, e = fd.ReadAt(v, 0); e != nil || !bytes.Equal(v, []byte(id)) {
			return result, errFolderChecksum
		}
		return result, nil
	case "文件校验":
		fd, st, e := f.input(a[0], 4<<30)
		if e != nil {
			return result, e
		}
		sha, e := digestReader(ctx, io.LimitReader(fd, st.Size()))
		if check := checkedClose(fd, st); check != nil {
			return result, check
		}
		if e != nil {
			return result, e
		}
		if len(a) == 2 && !strings.EqualFold(sha, a[1]) {
			return result, fileFailure("checksum", "SHA-256 不一致，实际 SHA-256："+sha)
		}
		result.Checksum = &station.ArchiveDigest{SHA256: sha, Bytes: st.Size()}
		return result, nil
	case "ZIP打包":
		names, err := f.archiveNames(a)
		if err != nil {
			return result, err
		}
		return f.stageResult(ctx, "成果/packed-"+id+".zip", archiveLimit, func(w io.Writer) error { return f.pack(ctx, w, a, names) })
	case "ZIP解包":
		return f.unpack(ctx, id, a[0])
	case "表格查询":
		return f.query(ctx, id, q.Args)
	case "表格概览", "表格统计", "表格转Excel":
		return f.table(ctx, id, q)
	case "图片裁剪", "图片转格式", "图片改尺寸":
		return f.imageTask(ctx, id, q)
	}
	return f.externalTask(ctx, id, q)
}
