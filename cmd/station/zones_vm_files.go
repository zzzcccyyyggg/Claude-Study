package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"path"
	"slices"
	"strings"
	"wscompute/gate"
	"wscompute/proto"
	"wscompute/station"
)

var errVMFiles = errors.New("虚拟机文件操作参数或回复无效")

// The owner check and allocation of a private guest namespace belong to the
// zone. Here the path must also survive the PC, Windows and guest validators.
func vmCopyPath(name string, put bool) (string, error) {
	guest := name
	if !strings.HasPrefix(guest, "/") {
		guest = "/home/dev/" + name
	}
	rel, ok := station.GuestFilePath(guest, put)
	if !ok || strings.EqualFold(strings.SplitN(rel, "/", 2)[0], ".pc") {
		return "", errVMFiles
	}
	if clean, err := station.CleanRel(rel); err != nil || clean != rel {
		return "", errVMFiles
	}
	return guest, nil
}

// A missing byte count cannot stand in for a successfully copied empty file.
type vmCopyReceipt struct {
	Bytes   *int64 `json:"bytes"`
	Path    string `json:"path"`
	Renamed bool   `json:"renamed"`
}

// Only a confirmed new result for this copy may be read back and removed.
// A collision adds the station's 12-character suffix before the extension.
func vmResultMatches(guest string, receipt vmCopyReceipt) bool {
	expected, changed := station.VMResultName(guest)
	name, ok := strings.CutPrefix(receipt.Path, "成果/")
	if !ok || !station.ValidSharedName(name) || station.InternalLeaf(name) {
		return false
	}
	if name == expected {
		return receipt.Renamed == changed
	}
	ext := path.Ext(expected)
	suffix, ok := strings.CutPrefix(name, strings.TrimSuffix(expected, ext)+"-")
	if !ok || !receipt.Renamed {
		return false
	}
	suffix, ok = strings.CutSuffix(suffix, ext)
	if !ok || len(suffix) != 12 {
		return false
	}
	for _, r := range suffix {
		if !(r >= 'A' && r <= 'Z' || r >= '2' && r <= '7') {
			return false
		}
	}
	return true
}

func vmFilesAllowed(st proto.PcStatus) bool {
	return st.Online && !st.Paused && st.VMFilesSupported && slices.Contains(st.Effective, "native")
}

// The PC file client checks the current grants and power state first.
// A file operation does not require a workspace stream. An already
// running guest needs neither a power request nor a connection attempt.
func vmFileStartup(st proto.PcStatus) (bool, error) {
	if !vmFilesAllowed(st) {
		return false, errors.New("当前不允许虚拟机文件操作")
	}
	switch st.VMState {
	case "off", "starting", "configuring":
		return true, nil
	case "running":
		return false, nil
	case "stopping":
		return false, errors.New("虚拟机正在关机，等关机完成后再运行")
	default:
		return false, errors.New("虚拟机尚未就绪")
	}
}

// The gate rewrites each wire ID. Cancellation identifies the copy using
// its independent 32-hex ID. Join the cancellation before reusing the slot.
func (s *localSlot) requestVMCopy(ctx context.Context, t *labTask, kind string, q station.VMFileRequest, result *vmCopyReceipt) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	done := make(chan struct{})
	cancelID := s.seq + 2
	stop := context.AfterFunc(ctx, func() {
		defer close(done)
		m, err := proto.NewMsg("vm.files.cancel", cancelID, map[string]string{"id": q.ID})
		if err == nil {
			_, _ = s.gateway.Handle(m)
		}
	})
	err := s.call(t, kind, q, result)
	if !stop() {
		<-done
		s.seq = cancelID
		t.Trace = append(t.Trace, "vm.files.cancel")
	}
	return err
}

func (s *localSlot) stageVMInput(ctx context.Context, t *labTask, name string, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(data) > station.InlineBytes {
		s.seq++
		trace, err := s.gateway.PutLocalBlocks(ctx, s.seq, name, data)
		t.Trace = append(t.Trace, trace...)
		return err
	}
	q := proto.PutReq{Path: name, Size: int64(len(data)), Sha256: digestFile(data), Data: data}
	var ack proto.PutReply
	if err := s.call(t, "put", q, &ack); err != nil {
		return err
	}
	if !ack.Done || ack.Same || ack.Xfer != "" {
		return errVMFiles
	}
	return nil
}

// All temporary station-side files belong to this one transaction. The
// guest keeps its own copy until its disposable slot closes.
func (s *localSlot) vmFiles(ctx context.Context, mode, name string, data []byte) (t labTask, err error) {
	t.Task = mode
	if err = ctx.Err(); err != nil {
		return t, err
	}
	if !s.vmEnabled || !vmFilesAllowed(s.gateway.LocalStatus()) {
		return t, errors.New("当前不允许虚拟机文件操作")
	}
	put := mode == "put"
	switch mode {
	case "ensure", "stop":
		if name != "" || data != nil {
			return t, errVMFiles
		}
		if err = s.call(&t, "vm."+mode, struct{}{}, &struct{}{}); err != nil {
			return t, err
		}
		// This adapter publishes the new state on the control pipe before
		// replying. Reading it locally avoids adding a second PC request.
		st := s.gateway.LocalStatus()
		t.Status = &st
		expected := "running"
		if mode == "stop" {
			expected = "off"
			s.resetPortStream()
		}
		if !vmFilesAllowed(st) || st.VMState != expected {
			return t, errors.New("虚拟机状态不符")
		}
		t.State = expected
		return t, nil
	case "put", "get":
		if !put && data != nil || len(data) > gate.LocalAttachmentLimit {
			return t, errVMFiles
		}
	default:
		return t, errVMFiles
	}
	guest, err := vmCopyPath(name, put)
	if err != nil {
		return t, err
	}
	st, err := s.ensureCopyGuest(ctx, &t)
	if err != nil {
		return t, err
	}

	var id [16]byte
	rand.Read(id[:])
	q := station.VMFileRequest{ID: hex.EncodeToString(id[:]), Guest: guest}
	var scratch string
	defer func() {
		if scratch != "" {
			var removed station.RmReply
			if e := s.call(&t, "rm", station.PathReq{Path: scratch}, &removed); e != nil || removed.Removed != 1 {
				err = errors.Join(err, errors.New("未能回收算力站临时文件"), e)
			}
		}
		st = s.gateway.LocalStatus()
		t.Status = &st
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		if err == nil && (!vmFilesAllowed(st) || st.VMState != "running") {
			err = errVMFiles
		}
		if err != nil {
			t.File = nil
			t.State = ""
		}
	}()
	if put {
		q.Path = "素材/vm-" + q.ID + ".bin"
		if err = s.stageVMInput(ctx, &t, q.Path, data); err != nil {
			return t, err
		}
		scratch = q.Path
	}
	var receipt vmCopyReceipt
	if err = s.requestVMCopy(ctx, &t, "vm.files."+mode, q, &receipt); err != nil {
		return t, err
	}
	if receipt.Bytes == nil || *receipt.Bytes < 0 || *receipt.Bytes > gate.LocalAttachmentLimit {
		return t, errVMFiles
	}
	if put {
		if receipt.Path != guest || *receipt.Bytes != int64(len(data)) || receipt.Renamed {
			return t, errVMFiles
		}
	} else {
		if !vmResultMatches(guest, receipt) {
			return t, errVMFiles
		}
		scratch = receipt.Path
		if err = ctx.Err(); err != nil {
			return t, err
		}
		if !vmFilesAllowed(s.gateway.LocalStatus()) {
			return t, errVMFiles
		}
		// Use the actual station path on a collision. Only the stable original
		// guest name is returned to the owning conversation.
		t.ID = "vm-" + q.ID
		file := station.OutputFile{Path: scratch, Bytes: *receipt.Bytes}
		payload, e := s.fetchOutput(ctx, &t, file, true)
		s.clearReceiver(t.ID)
		t.ID = ""
		if e != nil {
			return t, e
		}
		if int64(len(payload)) != file.Bytes {
			return t, errVMFiles
		}
		display, _ := station.VMResultName(guest)
		t.File = &labFile{Name: display, Data: payload}
	}
	t.State = "done"
	return t, nil
}

func (s *localSlot) ensureCopyGuest(ctx context.Context, t *labTask) (proto.PcStatus, error) {
	var st proto.PcStatus
	var err error
	if err = s.call(t, "status", struct{}{}, &st); err != nil {
		return st, err
	}
	defer func() { t.Status = &st }()
	ensure, err := vmFileStartup(st)
	if err != nil {
		return st, err
	}
	if ensure {
		if err = ctx.Err(); err != nil {
			return st, err
		}
		if err = s.nativeRequest(ctx, t, "vm.ensure", struct{}{}, &struct{}{}); err != nil {
			return st, err
		}
		st = s.gateway.LocalStatus()
	}
	if !vmFilesAllowed(st) || st.VMState != "running" {
		return st, errors.New("虚拟机尚未就绪")
	}
	return st, nil
}
