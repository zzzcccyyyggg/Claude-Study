package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"strings"
	"time"
	"wscompute/gate"
	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmagent"
)

// Tools belong to the launcher. A request, imported directory or replayed
// event cannot select a program on the current machine.
type stationToolset struct {
	dir       string
	tableOnly bool
}

// Verify before opening a saved session. Each newly started station
// independently checks the same executable before accepting any requests.
func storedToolset(args []string) (stationToolset, error) {
	if len(args) == 0 {
		return stationToolset{}, nil
	}
	if len(args) != 2 || args[0] != "-table-tools" || args[1] == "" {
		return stationToolset{}, errors.New("expected -table-tools ABSOLUTE_LOCAL_DIRECTORY")
	}
	tools := stationToolset{dir: args[1], tableOnly: true}
	if err := tools.bind(new(vmagent.FolderService)); err != nil {
		return stationToolset{}, err
	}
	return tools, nil
}

func (t stationToolset) bind(f *vmagent.FolderService) error {
	if t.tableOnly {
		return f.UseWindowsTableTool(t.dir)
	}
	if t.dir != "" {
		return f.UseWindowsTools(t.dir)
	}
	return nil
}

// Every workstation has an independent gateway, private folder and queue.
type localSlot struct {
	proxy      *slotProxy
	vmEnabled  bool
	receivers  map[string]receiverScratch
	worker     *os.Process
	observed   chan proto.WorkspaceRegion
	region     proto.WorkspaceRegion
	gateway    gate.Replay
	done       chan error
	cleanup    func()
	seq        uint64
	checks     map[string]slotJobCheck
	folders    []stationFolder
	stages     []*pcStage
	unfinished *pcSyncSession
	toolJobs   []pcToolReceipt
	portTimes  map[int]time.Time
	portTurn   string
}

func openLocalSlot() (*localSlot, error) { return openSlotWithTools("") }
func openSlotWithTools(tools string) (*localSlot, error) {
	return openSlotMode(stationToolset{dir: tools}, false)
}
func openSlotWithVM(tools string) (*localSlot, error) {
	return openSlotMode(stationToolset{dir: tools}, true)
}
func openSlotMode(tools stationToolset, vm bool) (*localSlot, error) {
	f, cleanup, e := openStationFolder(tools)
	if e != nil {
		return nil, e
	}
	s := newSlot()
	var guest *nativeLink
	s.cleanup = cleanup
	if vm {
		var finish func()
		guest, finish, e = openZoneVMGuest()
		if e != nil {
			cleanup()
			return nil, e
		}
		s.enableVMFiles()
		s.cleanup = func() { finish(); cleanup() }
	}
	a, b := net.Pipe()
	go func() { defer b.Close(); s.done <- serveObserved(b, f, guest, s.observed) }()
	if e = s.gateway.AttachLocal(a); e != nil {
		a.Close()
		<-s.done
		s.cleanup()
		return nil, e
	}
	return s, nil
}

func newSlot() *localSlot {
	s := &localSlot{done: make(chan error, 1), observed: make(chan proto.WorkspaceRegion, 1)}
	s.gateway.State = gate.Snapshot{Paired: true, Caps: []string{"workspace-region"}, Policy: gate.PolicyFile{Server: []string{"task"}, Set: []string{"task"}}}
	return s
}

func openStationFolder(tools stationToolset) (*vmagent.FolderService, func(), error) {
	dir, e := os.MkdirTemp("", "zones-slot-")
	if e != nil {
		return nil, nil, e
	}
	d, e := vmagent.OpenDiskProjects(dir)
	if e != nil {
		os.RemoveAll(dir)
		return nil, nil, e
	}
	area, e := vmagent.OpenFileArea(d, 64<<20)
	if e != nil {
		d.Close()
		os.RemoveAll(dir)
		return nil, nil, e
	}
	f, e := vmagent.OpenFolderService(area)
	if e != nil {
		area.Close()
		d.Close()
		os.RemoveAll(dir)
		return nil, nil, e
	}
	f.ArchivePath = pcArchivePath
	// Deduplicate within one live, generated input batch only. A shared
	// station disk may also hold files for another turn or a VM result.
	f.AllowReuse = func(from, to string) bool {
		prefix := strings.TrimSuffix(from, pcArchivePath(from))
		return prefix != "" && prefix == strings.TrimSuffix(to, pcArchivePath(to))
	}
	cleanup := func() { f.Close(); area.Close(); d.Close(); os.RemoveAll(dir) }
	if e = tools.bind(f); e != nil {
		cleanup()
		return nil, nil, e
	}
	return f, cleanup, nil
}

func (s *localSlot) configure(ctx context.Context, next proto.WorkspaceRegion) error {
	if !next.Valid() {
		return errors.New("无效的工作区区域设置")
	}
	if s.proxy != nil {
		_, e := s.remote(stationCall{Op: "configure", Region: next}, nil)
		return e
	}
	if s.region == next {
		return nil
	}
	publish := s.gateway.PublishLocalRegion
	if s.vmEnabled && slices.Contains(s.gateway.State.Policy.Set, "native") {
		publish = s.gateway.PublishLocalVMFileRegion
	}
	if e := publish(next); e != nil {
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
	Cancel *taskReceipt `json:"cancel_receipt,omitempty"`
	// Preserve the wire name introduced with table and archive receipts.
	Receipt         *taskReceipt           `json:"table_receipt,omitempty"`
	WaitInfo        *fixedWait             `json:"wait_info,omitempty"`
	Deferred        *station.OutputFile    `json:"deferred,omitempty"`
	ReadyImage      *station.OutputFile    `json:"ready_image,omitempty"`
	Upload          *uploadReceipt         `json:"upload,omitempty"`
	ReceiverProcess bool                   `json:"receiver_process,omitempty"`
	Reused          int                    `json:"resumed_blocks,omitempty"`
	Saved           int                    `json:"saved_blocks,omitempty"`
	SavedBytes      int64                  `json:"saved_bytes,omitempty"`
	Status          *proto.PcStatus        `json:"status,omitempty"`
	Region          *proto.WorkspaceRegion `json:"region,omitempty"`
	ID              string                 `json:"id"`
	Task            string                 `json:"task"`
	State           string                 `json:"state"`
	Trace           []string               `json:"requests"`
	Text            string                 `json:"text"`
	File            *labFile               `json:"file,omitempty"`
	ResultTooLarge  bool                   `json:"result_too_large,omitempty"`
}

func (s *localSlot) call(t *labTask, kind string, q, v any) error {
	return s.callPC(t, kind, q, v, false)
}

var errPCNotFound = errors.New("notfound")

func (s *localSlot) callPC(t *labTask, kind string, q, v any, distinguishRateLimit bool) error {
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
			if body.Code == "busy" && distinguishRateLimit && body.Msg == "每秒请求过多，请稍后再试" {
				return errPCRate
			}
			if body.Code == "busy" {
				return gate.ErrLocalBusy
			}
			if body.Code == "notfound" {
				return fmt.Errorf("%w %s", errPCNotFound, body.Msg)
			}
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
