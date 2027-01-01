package vmagent

import (
	"context"
	"io"
	"time"
	"wscompute/proto"
)

type folderProgressKey struct{}
type folderProgressSink func(int64) error

// HandleWithProgress preserves the single final reply. Checkpoints belong to
// the current private request ID and are enabled only for commit and sum.
func (f *FolderService) HandleWithProgress(ctx context.Context, req proto.Msg, send func(proto.Msg) error) (proto.Msg, error) {
	if send == nil || req.T != "fixture.folder" || req.ID == 0 || len(req.Body) > 512 {
		return f.Handle(ctx, req)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	notify := folderProgressSink(func(n int64) error {
		m, err := proto.NewMsg("progress", req.ID, proto.Progress{Done: n})
		if err != nil {
			return err
		}
		return send(m)
	})
	return f.Handle(context.WithValue(ctx, folderProgressKey{}, notify), req)
}

type folderCheckReader struct {
	io.Reader
	last time.Time
	now  func() time.Time
	done int64
	send folderProgressSink
}

func (r *folderCheckReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if n > 0 {
		r.done += int64(n)
		if now := r.now(); now.Sub(r.last) >= 5*time.Second {
			r.last = now
			if e := r.send(r.done); e != nil {
				return 0, e
			}
		}
	}
	return n, err
}

func (f *FolderService) checkingReader(ctx context.Context, src io.Reader) io.Reader {
	report, _ := ctx.Value(folderProgressKey{}).(folderProgressSink)
	if report == nil {
		return src
	}
	return &folderCheckReader{Reader: src, last: f.now(), now: f.now, send: report}
}
