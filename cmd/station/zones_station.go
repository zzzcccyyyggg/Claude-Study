package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"os"
	"path"
	"time"
	"wscompute/gate"
	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmagent"
)

// Every workstation has an independent gateway, private folder and queue.
type localSlot struct {
	observed chan proto.WorkspaceRegion
	region   proto.WorkspaceRegion
	gateway  gate.Replay
	done     chan error
	cleanup  func()
	seq      uint64
}

func openLocalSlot() (*localSlot, error) { return openSlotWithTools("") }
func openSlotWithTools(tools string) (*localSlot, error) {
	dir, e := os.MkdirTemp("", "zones-slot-")
	if e != nil {
		return nil, e
	}
	d, e := vmagent.OpenDiskProjects(dir)
	if e != nil {
		os.RemoveAll(dir)
		return nil, e
	}
	area, e := vmagent.OpenFileArea(d, 64<<20)
	if e != nil {
		d.Close()
		os.RemoveAll(dir)
		return nil, e
	}
	f, e := vmagent.OpenFolderService(area)
	if e != nil {
		area.Close()
		d.Close()
		os.RemoveAll(dir)
		return nil, e
	}
	s := &localSlot{done: make(chan error, 1), observed: make(chan proto.WorkspaceRegion, 1)}
	s.cleanup = func() { f.Close(); area.Close(); d.Close(); os.RemoveAll(dir) }
	if tools != "" {
		if e = f.UseWindowsTools(tools); e != nil {
			s.cleanup()
			return nil, e
		}
	}
	s.gateway.State = gate.Snapshot{Paired: true, Caps: []string{"workspace-region"}, Policy: gate.PolicyFile{Server: []string{"task"}, Set: []string{"task"}}}
	a, b := net.Pipe()
	go func() { defer b.Close(); s.done <- serveObserved(b, f, nil, s.observed) }()
	if e = s.gateway.AttachLocal(a); e != nil {
		a.Close()
		<-s.done
		s.cleanup()
		return nil, e
	}
	return s, nil
}
func (s *localSlot) close() { s.gateway.Close(); <-s.done; s.cleanup() }

func (s *localSlot) configure(ctx context.Context, next proto.WorkspaceRegion) error {
	if !next.Valid() {
		return errors.New("无效的工作区区域设置")
	}
	if s.region == next {
		return nil
	}
	if e := s.gateway.PublishLocalRegion(next); e != nil {
		return e
	}
	select {
	case got := <-s.observed:
		if got != next {
			return errors.New("算力站区域设置不一致")
		}
		s.region = got
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(5 * time.Second):
		return errors.New("算力站未收到区域设置")
	}
}

type labFile struct {
	Name string `json:"name"`
	Data []byte `json:"data"`
}
type labTask struct {
	Status *proto.PcStatus        `json:"status,omitempty"`
	Region *proto.WorkspaceRegion `json:"region,omitempty"`
	ID     string                 `json:"id"`
	Task   string                 `json:"task"`
	State  string                 `json:"state"`
	Trace  []string               `json:"requests"`
	Text   string                 `json:"text"`
	File   *labFile               `json:"file,omitempty"`
}

func (s *localSlot) call(t *labTask, kind string, q, v any) error {
	s.seq++
	m, e := proto.NewMsg(kind, s.seq, q)
	if e != nil {
		return e
	}
	t.Trace = append(t.Trace, kind)
	started := time.Now()
	r, e := s.gateway.Handle(m)
	if e != nil {
		return e
	}
	if r.ID != m.ID {
		return errors.New("网关回复编号不一致")
	}
	if r.T == "error" {
		var body proto.ErrorBody
		if r.Decode(&body) == nil {
			return fmt.Errorf("%s %s", body.Code, body.Msg)
		}
	}
	if r.T != "reply" || r.Decode(v) != nil {
		return errors.New("网关回复无效")
	}
	// Inline transfers have no finish frame. Measure the actual local
	// request and response, after checking that the gateway accepted it.
	size := 0
	if kind == "put" {
		if put, ok := v.(*proto.PutReply); ok && put.Done {
			size = len(q.(proto.PutReq).Data)
		}
	}
	if kind == "get" {
		if get, ok := v.(*proto.GetReply); ok {
			size = len(get.Data)
		}
	}
	if size > 0 {
		s.gateway.RecordLocalInline(kind, size, started)
	}
	return nil
}
func digestFile(raw []byte) string { return fmt.Sprintf("%x", sha256.Sum256(raw)) }

// Only an explicit workspace step selects a fixed task. No paths or
// executable instructions are taken from chat text.
func (s *localSlot) run(ctx context.Context, kind string, files []labFile, params ...string) (t labTask, e error) {
	t.Task = kind
	q, paths, files, e := zoneTask(kind, fmt.Sprintf("素材/批次-%d/", s.seq+1), files, params)
	if e != nil {
		return t, e
	}
	for i, f := range files {
		if e = ctx.Err(); e != nil {
			return t, e
		}
		if len(f.Data) > station.InlineBytes {
			s.seq++
			trace, err := s.gateway.PutLocalBlocks(ctx, s.seq, paths[i], f.Data)
			t.Trace = append(t.Trace, trace...)
			if err != nil {
				return t, err
			}
			continue
		}
		var put proto.PutReply
		if e = s.call(&t, "put", proto.PutReq{Path: paths[i], Size: int64(len(f.Data)), Sha256: digestFile(f.Data), Data: f.Data}, &put); e != nil {
			return t, e
		}
		if !put.Done {
			return t, errors.New("附件没有完整写入")
		}
	}
	if e = ctx.Err(); e != nil {
		return t, e
	}
	var job station.JobInfo
	if e = s.call(&t, "run", q, &job); e != nil {
		return t, e
	}
	t.ID = job.ID
	for job.State == "queued" || job.State == "running" {
		select {
		case <-ctx.Done():
			var ignored any
			s.call(&t, "cancel", station.TaskAction{ID: t.ID}, &ignored)
			return t, ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
		job = station.JobInfo{}
		if e = s.call(&t, "wait", station.TaskAction{ID: t.ID}, &job); e != nil {
			return t, e
		}
	}
	t.State = job.State
	if t.ID == "" || t.ID != job.ID || job.Task != kind || t.State != "done" {
		return t, errors.New("算力任务没有正常完成")
	}
	switch {
	case job.Checksum != nil:
		if len(files) != 1 || job.Checksum.SHA256 != digestFile(files[0].Data) || job.Checksum.Bytes != int64(len(files[0].Data)) {
			return t, errors.New("校验结果与附件不符")
		}
		t.Text = fmt.Sprintf("%s 共 %d 字节，SHA-256 为 %s", files[0].Name, job.Checksum.Bytes, job.Checksum.SHA256)
	case job.Output != nil || job.Frame != nil:
		knownSize := job.Output != nil
		if !knownSize {
			job.Output = &station.OutputFile{Path: job.Frame.Path}
		}
		if job.Output.Bytes > station.InlineBytes || path.Dir(job.Output.Path) != "成果" {
			return t, errors.New("成果超出演示下载范围")
		}
		var get proto.GetReply
		if e = s.call(&t, "get", proto.GetReq{Path: job.Output.Path, Max: station.InlineBytes}, &get); e != nil {
			return t, e
		}
		if get.Xfer != "" || knownSize && get.Size != job.Output.Bytes || get.Size != int64(len(get.Data)) || get.Sha256 != digestFile(get.Data) {
			return t, errors.New("成果内容不完整")
		}
		t.File = &labFile{Name: path.Base(job.Output.Path), Data: get.Data}
		t.Text = fmt.Sprintf("%s已完成，生成 %d 字节的文件。", kind, get.Size)
	case job.CSV != nil:
		t.Text = fmt.Sprintf("表格共 %d 行，%d 列。", job.CSV.Rows, len(job.CSV.Columns))
	case job.Stats != nil:
		t.Text = fmt.Sprintf("统计完成，共 %d 行，%d 列。", job.Stats.Rows, len(job.Stats.Columns))
	case job.Unpacked != nil:
		t.Text = fmt.Sprintf("解包完成，共 %d 个文件，%d 字节。", job.Unpacked.Files, job.Unpacked.Bytes)
	case job.Query != nil:
		t.Text = fmt.Sprintf("查询完成，共 %d 行，%d 列。", job.Query.Rows, len(job.Query.Columns))
	case job.Video != nil:
		t.Text = fmt.Sprintf("视频 %d × %d，时长 %d 毫秒。", job.Video.Width, job.Video.Height, job.Video.DurationMS)
	case kind == "工具自检":
		t.Text = "工具自检已完成。"
	case kind == "自检":
		t.Text = "算力站自检已完成。"
	default:
		return t, errors.New("算力任务缺少结果")
	}
	return t, nil
}
