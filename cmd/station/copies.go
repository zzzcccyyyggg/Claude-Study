package main

import (
	"context"
	"errors"
	"slices"
	"sync"
	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmagent"
	"wscompute/vmproto"
)

func (n *nativeLink) cancelLocked() {
	for _, cancel := range n.copies {
		cancel()
	}
}

func (n *nativeLink) fileRequest(parent context.Context, m proto.Msg, dst *proto.Session, folder *vmagent.FolderService, publish func() error, wg *sync.WaitGroup) error {
	q, err := station.DecodeFileRequest(m.T, m.Body)
	if err != nil || m.ID == 0 {
		return sendFailure(dst, m.ID, "badrequest", "文件复制请求无效")
	}
	reply := func(body any) error {
		out, e := proto.NewMsg("reply", m.ID, body)
		if e != nil {
			return e
		}
		return dst.Send(out)
	}
	n.mu.Lock()
	if m.T == "vm.files.cancel" {
		cancel, found := n.copies[q.ID]
		if found {
			cancel()
		}
		n.mu.Unlock()
		return reply(map[string]bool{"found": found})
	}
	if n.streams == nil || !n.availableLocked() || n.state.VMState != "running" || !slices.Contains(n.session.Caps, "vm-files") {
		n.mu.Unlock()
		return sendFailure(dst, m.ID, "vm_off", "虚拟机尚未就绪")
	}
	if n.copies[q.ID] != nil || len(n.copies) >= 16 {
		n.mu.Unlock()
		return sendFailure(dst, m.ID, "busy", "文件复制编号重复或请求过多")
	}
	if n.copies == nil {
		n.copies = make(map[string]context.CancelFunc)
	}
	ctx, cancel := context.WithCancel(parent)
	n.copies[q.ID] = cancel
	n.mu.Unlock()
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer cancel()
		put := m.T == "vm.files.put"
		result, e := folder.CopyStream(ctx, n.streams, put, q)
		n.mu.Lock()
		delete(n.copies, q.ID)
		n.mu.Unlock()
		if parent.Err() != nil {
			return
		}
		var ve *vmproto.Error
		switch {
		case errors.As(e, &ve):
			e = sendFailure(dst, m.ID, ve.Code, ve.Msg)
		case errors.Is(e, context.Canceled):
			e = sendFailure(dst, m.ID, "cancelled", "复制已取消")
		case e != nil:
			e = sendFailure(dst, m.ID, "copy", "文件复制失败，请核对文件和目标目录")
		default:
			if !put {
				e = publish()
			}
			if e == nil {
				e = reply(result)
			}
		}
		if e != nil {
			dst.Close()
		}
	}()
	return nil
}
