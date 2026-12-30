package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"path"
	"reflect"
	"slices"
	"testing"
	"time"

	"wscompute/gate"
	"wscompute/station"
)

func deferredWorkerSlot(t *testing.T, raw []byte) (*localSlot, context.Context, pcFolderRequest) {
	t.Helper()
	s, err := openLocalSlot()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.close)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	a := &uploadAttempt{request: "turn-one", batch: s.seq + 1}
	launch, err := s.executeFixed(ctx, true, a, "ZIP打包", []labFile{{Name: "样本.txt", Data: raw}})
	if err != nil || launch.ID == "" || launch.File != nil || launch.Deferred != nil {
		t.Fatal(launch, err)
	}
	return s, ctx, pcFolderRequest{"pc-get-fixed", launch.ID, a.request, "成果/packed-" + launch.ID + ".zip"}
}

func deferredWorkerWait(t *testing.T, ctx context.Context, s *localSlot, q pcFolderRequest) labTask {
	t.Helper()
	v := slotTestWait(t, context.WithValue(ctx, deferFixedGet{}, true), s, q.Job)
	if v.State != "done" || v.Text != q.Path || v.File != nil || v.Deferred == nil || v.Deferred.Path != q.Path ||
		v.Deferred.Bytes <= 0 || !slices.Equal(v.Trace, []string{"wait"}) || v.ReceiverProcess || v.ResultTooLarge {
		t.Fatal(v)
	}
	if stat := s.lastStatus().LastXfer; stat == nil || stat.Kind != "put" {
		t.Fatal("wait transferred bytes", stat)
	}
	return v
}

// Exercise both sides of the private JSON relay with a real local station
// and an in-memory workspace pipe. No child program is needed.
type deferredWorkerWire struct {
	ctx     context.Context
	p       *zoneSupervisor
	replies bytes.Buffer
	calls   []stationCall
}

func (w *deferredWorkerWire) Write(raw []byte) (int, error) {
	var up workspaceUp
	if station.DecodeStrict(raw, &up) != nil || up.Call == nil {
		return 0, errWorker
	}
	w.calls = append(w.calls, *up.Call)
	reply, err := w.p.station(w.ctx, *up.Call, nil)
	if err != nil {
		return 0, err
	}
	return len(raw), json.NewEncoder(&w.replies).Encode(workspaceDown{Answer: &reply})
}

func TestDeferredWorkerRelay(t *testing.T) {
	raw := []byte("fixture for relay")
	s, ctx, q := deferredWorkerSlot(t, raw)
	key := stationAddress{Comm: "ws01", Work: "ws02", Slot: 2, Allocation: 1}
	w := &deferredWorkerWire{ctx: ctx, p: &zoneSupervisor{stations: map[stationAddress]*ownedStation{key: {slot: s}}}}
	pipe := &workspacePipe{in: bufio.NewScanner(&w.replies), out: json.NewEncoder(w)}
	proxy := &localSlot{proxy: &slotProxy{pipe: pipe, address: key}}
	start := s.seq
	done := deferredWorkerWait(t, ctx, proxy, q)
	if len(w.calls) == 0 || s.seq != start+uint64(len(w.calls)) {
		t.Fatal("expected just the wait observations", w.calls)
	}
	for _, call := range w.calls {
		if call.Address != key || call.Op != "wait" || call.ID != q.Job || !call.DeferGet {
			t.Fatal(call)
		}
	}
	proxy.forget(q.Job)
	if _, ok := s.checks[q.Job]; ok {
		t.Fatal("active job survived forget")
	}
	reply, err := proxy.readPCFolder(ctx, q)
	if err != nil || reply == nil || reply.Member == nil || reply.Member.File == nil {
		t.Fatal(reply, err)
	}
	v := reply.Member
	want := labTask{ID: q.Job, Task: "ZIP打包", State: "done", Trace: []string{"get"}, File: v.File}
	if !reflect.DeepEqual(*v, want) || v.File.Name != path.Base(q.Path) || int64(len(v.File.Data)) != done.Deferred.Bytes {
		t.Fatal(v)
	}
	checkPackedResult(t, v.File.Data, raw)
	if stat := proxy.lastStatus().LastXfer; stat == nil || stat.Kind != "get" || stat.Bytes != done.Deferred.Bytes {
		t.Fatal(stat)
	}
	for _, call := range []stationCall{
		{Address: key, Op: "wait", ID: q.Job, DeferGet: true, Interrupt: true},
		{Address: key, Op: "forget", ID: q.Job, DeferGet: true},
	} {
		if _, e := w.p.station(ctx, call, nil); e == nil {
			t.Fatal("invalid deferred action", call)
		}
	}
}

func TestDeferredWorkerBinding(t *testing.T) {
	s, ctx, q := deferredWorkerSlot(t, []byte("hello"))
	reject := func(bad pcFolderRequest) {
		t.Helper()
		seq := s.seq
		if v, e := s.readPCFolder(ctx, bad); e == nil || v != nil || s.seq != seq {
			t.Fatal("unbound request reached station", bad, v, e)
		}
	}
	reject(q)
	done := deferredWorkerWait(t, ctx, s, q)
	size := done.Deferred.Bytes
	done.Deferred.Path, done.Deferred.Bytes = "成果/changed.zip", 1
	s.forget(q.Job)
	// A virtual VM result on this turn can never grant fixed-output access.
	foreign := "成果/packed-foreign.zip"
	s.rememberStage(&pcStage{request: q.Request, job: q.Job, results: map[string]pcStagedFile{foreign: {size: 1}}})
	for _, bad := range []pcFolderRequest{
		{q.Op, q.Job, "turn-two", q.Path}, {q.Op, "foreign", q.Request, q.Path}, {q.Op, "", q.Request, q.Path},
		{q.Op, q.Job, q.Request, foreign}, {q.Op, q.Job, q.Request, "成果"}, {q.Op, q.Job, q.Request, "成果/../" + q.Path},
		{q.Op, q.Job, q.Request, "素材/样本.txt"}, {"pc-get", q.Job, q.Request, q.Path},
	} {
		reject(bad)
	}
	f := &s.folders[0]
	f.imageBatch = true
	reject(q)
	f.imageBatch = false
	f.results[0] = foreign
	reject(q)
	f.results[0] = q.Path
	if f.deferred.Bytes != size || f.deferred.Path != q.Path {
		t.Fatal("live grant aliased the wait result")
	}
	for _, op := range []string{"pc-ls", "pc-du"} {
		view := q
		view.Op = op
		v, e := s.readPCFolder(ctx, view)
		if e != nil || v == nil || v.Member != nil {
			t.Fatal(v, e)
		}
		if op == "pc-ls" && (v.List == nil || len(v.List.Entries) != 1 || v.List.Entries[0].Size != size) ||
			op == "pc-du" && (v.Usage == nil || v.Usage.Files != 1 || v.Usage.Bytes != size) {
			t.Fatal("deferred result not visible", op, v)
		}
	}
	f.deferred.Bytes++
	if v, e := s.readPCFolder(ctx, q); e == nil || v != nil || s.lastStatus().LastXfer.Kind != "put" {
		t.Fatal("size mismatch fetched", v, e)
	}
	f.deferred.Bytes = size
	s.gateway.State.Policy.Set = nil
	if v, e := s.readPCFolder(ctx, q); e == nil || v != nil {
		t.Fatal("revoked grant", v, e)
	}
	s.gateway.State.Policy.Set = []string{"task"}
	var moved struct {
		Moved bool `json:"moved"`
	}
	if e := s.call(&labTask{}, "mv", station.MoveReq{From: q.Path, To: foreign}, &moved); e != nil || !moved.Moved {
		t.Fatal(e)
	}
	if v, e := s.readPCFolder(ctx, q); e == nil || v != nil {
		t.Fatal("missing result fetched", v, e)
	}
	reject(pcFolderRequest{q.Op, q.Job, q.Request, foreign})
}

func TestDeferredWorkerBlocks(t *testing.T) {
	raw := make([]byte, station.InlineBytes+4096)
	rng := rand.New(rand.NewPCG(23, 42))
	for i := range raw {
		raw[i] = byte(rng.Uint32())
	}
	s, ctx, q := deferredWorkerSlot(t, raw)
	small := context.WithValue(ctx, stationResultBudget{}, int64(station.InlineBytes))
	done := deferredWorkerWait(t, small, s, q)
	s.forget(q.Job)
	if v, e := s.readPCFolder(small, q); !errors.Is(e, errHistoryCapacity) || v != nil || len(s.receivers) != 0 || s.lastStatus().LastXfer.Kind != "put" {
		t.Fatal("block budget checked at wrong time", v, e)
	}
	v, e := s.readPCFolder(context.WithValue(ctx, stationResultBudget{}, done.Deferred.Bytes), q)
	if e != nil || v == nil || v.Member == nil || v.Member.File == nil || int64(len(v.Member.File.Data)) != done.Deferred.Bytes ||
		!slices.Equal(v.Member.Trace, []string{"get", "xfer.pc", "want", "sum"}) {
		t.Fatal(v, e)
	}
	checkPackedResult(t, v.Member.File.Data, raw)
}

func TestDeferredWorkerMetadata(t *testing.T) {
	ctx := context.WithValue(t.Context(), deferFixedGet{}, true)
	s := newSlot()
	for _, tc := range []struct {
		task, name string
		size       int64
		ok         bool
	}{
		{"ZIP打包", "packed-abc.zip", 1, true}, {"ZIP打包", "packed-other-abc.zip", 1, false},
		{"ZIP打包", "packed-abc.zip", 0, false}, {"ZIP打包", "packed-abc.zip", -1, false},
		{"ZIP打包", "packed-abc.zip", gate.LocalAttachmentLimit + 1, false},
		{"ZIP解包", "packed-abc.zip", 10, false}, {"图片裁剪", "image-abc.jpg", 10, true},
		{"图片转格式", "image-abc.png", 10, true}, {"图片改尺寸", "image-abc.bmp", 10, false},
		{"响度统一", "loudness-abc.m4a", 10, true}, {"PDF转图片", "pdf-images-abc.zip", 10, true},
		{"视频抽帧", "frame-abc.png", -1, true}, {"视频抽帧", "frame-abc.png", -2, false},
	} {
		if validDeferredOutput("abc", tc.task, station.OutputFile{Path: "成果/" + tc.name, Bytes: tc.size}) != tc.ok {
			t.Fatal(tc)
		}
	}
	task := labTask{ID: "abc", Task: "视频抽帧", State: "done"}
	job := station.JobInfo{ID: task.ID, Task: task.Task, State: task.State}
	job.Frame = &station.VideoFrame{Path: "成果/frame-abc.png", Width: 32, Height: 16}
	ref := slotJobCheck{task: task.Task}
	v, e := s.collectFixed(ctx, task, job, ref)
	if e != nil || v.Deferred == nil || v.Deferred.Bytes != -1 || v.Text != job.Frame.Path || v.File != nil || s.seq != 0 {
		t.Fatal(v, e)
	}
	ref.imageBatch = true
	if _, e := s.collectFixed(ctx, task, job, ref); e == nil {
		t.Fatal("accepted batch")
	}
	ref.imageBatch = false
	job.Frame.Width = 0
	if _, e := s.collectFixed(ctx, task, job, ref); e == nil {
		t.Fatal("invalid frame")
	}
}

func TestDeferredWorkerDefaultWait(t *testing.T) {
	s, ctx, q := deferredWorkerSlot(t, []byte("old path"))
	v := slotTestWait(t, ctx, s, q.Job)
	if v.Deferred != nil || v.File == nil || !slices.Equal(v.Trace, []string{"wait", "get"}) {
		t.Fatal(v)
	}
	if data, e := json.Marshal(v); e != nil || bytes.Contains(data, []byte(`"deferred"`)) {
		t.Fatal("legacy record changed")
	}
	if reply, e := s.readPCFolder(ctx, q); e == nil || reply != nil {
		t.Fatal("automatic collection exposed a deferred grant")
	}
}
