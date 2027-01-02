package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"time"
	"wscompute/orca"
	"wscompute/proto"
	"wscompute/station"
	"wscompute/workspace"
	"wscompute/wxbridge"
	"wscompute/xfer"
)

// The simulated UI ingress, workspace decisions, and delivery acknowledgements
// are distinct events. Chat text is never parsed as a station command.
type zoneInput struct {
	TreeEvents  []pcTreeEvent           `json:"tree_events,omitempty"`
	PC          *assistantPCInput       `json:"pc,omitempty"`
	Pair        *pairFixture            `json:"pair,omitempty"`
	PairID      string                  `json:"pairId,omitempty"`
	Days        int                     `json:"days,omitempty"`
	Seen        *seenInput              `json:"seen,omitempty"`
	Calibration *calibrationInput       `json:"calibration,omitempty"`
	Assistant   *assistantInput         `json:"assistant,omitempty"`
	Tick        *bridgeTickInput        `json:"tick,omitempty"`
	Index       int                     `json:"index,omitempty"`
	Interrupted *interruptedInput       `json:"interrupted,omitempty"`
	Output      *outputInput            `json:"output,omitempty"`
	Yield       *wxbridge.YieldEvent    `json:"yield,omitempty"`
	Stations    *[]workspace.Station    `json:"stations,omitempty"`
	Diagnostic  *diagRequest            `json:"diagnostic,omitempty"`
	Delivery    []wxbridge.ChatEvidence `json:"delivery,omitempty"`
	API         *panelRequest           `json:"api,omitempty"`
	Admin       *adminInput             `json:"admin,omitempty"`
	Panel       *panelInput             `json:"panel,omitempty"`
	Backend     *orca.Frame             `json:"backend,omitempty"`
	Snapshot    []byte                  `json:"snapshot,omitempty"`
	Params      []string                `json:"params,omitempty"`
	Zone        string                  `json:"zone,omitempty"`
	Roster      json.RawMessage         `json:"roster,omitempty"`
	Op          string                  `json:"op"`
	Message     *wxbridge.Event         `json:"message,omitempty"`
	Seconds     int                     `json:"seconds,omitempty"`
	Sequence    uint64                  `json:"seq,omitempty"`
	Mode        string                  `json:"mode,omitempty"`
	ID          string                  `json:"id,omitempty"`
	Task        string                  `json:"task,omitempty"`
	Answer      string                  `json:"answer,omitempty"`
	Slot        int                     `json:"slot,omitempty"`
}
type zoneTurn struct {
	trial                                 *panelTrialOrigin
	deferred                              *station.OutputFile
	stationSource                         string
	guest                                 *vmDeposit
	upload                                *pendingUpload
	nativeID                              string
	unverifiedGroupSender                 bool
	retryAgent                            *nativeAgent
	stagedAt                              time.Time
	outboxName                            string
	withheld                              bool
	legacySplit, legacyReply              bool
	job                                   *pendingStationJob
	images                                *pcImageBatch
	scripts                               *pcScriptBatch
	stationJobID, stationTask             string
	stationSlot                           int
	manualBackend, synthetic, viaCLI      bool
	choice                                wxbridge.ModelChoice
	groupHint                             *nativeGroupHint
	chat                                  *terminalTree
	stationAnswer, stationReceipt         string
	finalIDs                              []string
	dispatch                              turnDispatch
	canCompute                            bool
	channel                               *turnFiles
	digest                                string
	session                               string
	terminal                              orca.Turn
	id, work, peer, member, agent, thread string
	inputs                                []labFile
	output                                *labFile
	presented                             bool
	spentOffer                            bool
	legacyOffer                           bool
	decision                              *wxbridge.FileDecision
	scanner                               orca.FileScanner
	fileMeta                              orca.FileMeta
	members                               []pcMemberMeta
	zipSources                            []string
	treeFiles                             map[string]pcTreeFile
	treeDetached                          bool
}
type zoneSession struct {
	cli                          *zoneCLI
	vmEnabled                    bool
	pairs                        pairClock
	legacyConnection             bool
	legacyMode                   bool
	legacyClock                  bool
	legacyComponents             bool
	legacyStationPolicy          bool
	legacyOutput                 bool
	legacyOutputCapacity         bool
	legacyV19                    bool
	legacyV20                    bool
	legacyV21                    bool
	legacyV22                    bool
	legacyV23                    bool
	legacyV24                    bool
	legacyV25                    bool
	legacyV26                    bool
	legacyV27                    bool
	legacyV30                    bool
	legacyV31                    bool
	legacyV32                    bool
	legacyV33                    bool
	legacyV34                    bool
	legacyV35                    bool
	legacyV36                    bool
	legacyV37                    bool
	legacyV38                    bool
	legacyV40                    bool
	legacyV41                    bool
	legacyV42                    bool
	observedProfile              bool
	legacyDispatch               bool
	usedDispatchDetail           bool
	legacyEcho, usedEcho         bool
	legacySlotList, usedSlotList bool
	legacyMentions               bool
	usedReturnedNames            bool
	missingChannel               missingChannelState
	legacyMentionNotice          bool
	usedMentionNotice            bool
	legacyPausedOutputs          bool
	usedPausedOutputs            bool
	legacyRecoveryFailure        bool
	usedRecoveryFailure          bool
	recordMentionUpgrade         bool
	legacyListNames              bool
	unboundModes                 map[string]pendingMode
	legacyMessages, legacyReply  bool
	legacyFileLink, legacyFiles  bool
	legacyPair                   bool
	legacyHost, workerFault      bool
	archiveFault                 bool
	legacyArchive                bool
	legacyStorage                bool
	processes                    bool
	jobsLost                     bool
	legacyWorkflow               bool
	legacyInbound                bool
	legacyModel                  bool
	*zoneRoute
	routes       map[string]*zoneRoute
	names        map[string]string
	serial       uint32
	orcaRuntime  workspace.OrcaRuntime
	cleanup      workspace.HostClean
	catalog      workspace.SourceCatalog
	egress       workspace.EgressState
	telemetry    map[string]workspace.TelemetryFixture
	hostContacts map[string]string

	store      zoneStorage
	homes      *heartbeatHomes
	modeRead   *modeReading
	keptModes  map[string]keptMode
	modeUsed   bool
	supervised *workspacePipe
	fenced     bool

	history        *zoneHistory
	replaying      bool
	legacyCommands bool
	legacyEvents   bool
	legacyDelivery bool
	outcome        *recordedJob
	tools          stationToolset

	now     time.Time
	manager *workspace.Manager
}
type zoneRoute struct {
	literalNames   bool
	collectSource  string
	controlMode    string
	controlSeq     int64
	xferWorker     *xfer.PipeWorker
	assistantHost  *assistantHost
	archive        bridgeArchive
	calibration    *wxbridge.Calibration
	jobOwners      []stationOwner
	inbox          *xfer.Server
	inboxTimes     map[string]time.Time
	inboxStamp     time.Time
	modelsChanged  bool
	terminalOwners map[string]string
	terminalTrees  map[string]terminalTree
	fixture        orca.Fixture
	loop           bridgeLoop
	delivery       bridgeDelivery
	activity       orca.ActivityLedger
	outputs        *outputDirectory
	allocation     uint32
	fileJournals   map[string]*wxbridge.FileJournal
	claims         []claimReceipt
	dispatch       dispatchState
	stationMode    string
	yield          wxbridge.YieldLock
	backend        orca.Backend
	comm, work     string
	wechat         *wxbridge.Bridge
	roster         string
	queue          *orca.Bridge
	outbound       *wxbridge.Outbound
	offers         []zoneOffer
	slots          map[int]*localSlot
	turns          map[string]*zoneTurn
	seen           uint64
}
type row = map[string]any

func newZones() (*zoneSession, error) {
	return newZonesMode(false)
}
func newZonesMode(vm bool) (*zoneSession, error) {
	return newZonesForUser(vm, "")
}
func newZonesForUser(vm bool, user string) (*zoneSession, error) {
	return newZonesLaunch(vm, orcaLaunch{user: user})
}
func newZonesLaunch(vm bool, config orcaLaunch) (*zoneSession, error) {
	var m *workspace.Manager
	if vm {
		m = workspace.NewWithVMFiles()
	} else {
		m = workspace.New()
	}
	w, e := m.Create(workspace.CreateRequest{User: config.user})
	if e != nil {
		return nil, e
	}
	c, e := m.Create(workspace.CreateRequest{Role: workspace.Comm, Target: w.ID, Contact: "主控"})
	if e != nil {
		return nil, e
	}
	if e = m.SetContacts(c.ID, []workspace.Contact{{Name: "主控", Agent: config.primary()}}, []workspace.Group{{Name: "项目组", Self: "助手", Members: []string{"张三"}, Agent: "codex"}}); e != nil {
		return nil, e
	}
	for _, id := range []string{w.ID, c.ID} {
		if _, e = m.Setup(id, workspace.SetupInput{}); e != nil {
			return nil, e
		}
		if e = m.Start(id); e != nil {
			return nil, e
		}
	}
	if e = m.EnableLink(c.ID); e != nil {
		return nil, e
	}
	if e = m.Pair(c.ID); e != nil {
		return nil, e
	}
	if e = m.SetStations(w.ID, "single", []workspace.Station{{Slot: 1, Label: "一号", Online: true}, {Slot: 2, Label: "二号", Online: true}}); e != nil {
		return nil, e
	}
	z := newZoneHost(m)
	z.vmEnabled = vm
	z.names[w.ID] = "工作区 1"
	z.names[c.ID] = "通讯区 1"
	if e = z.activate(c.ID); e != nil {
		return nil, e
	}
	if e = z.allowFiles(true); e != nil {
		return nil, e
	}
	return z, nil
}

var errNoTurn = errors.New("该会话当前不可处理")

func (z *zoneSession) authorized(t *zoneTurn) bool {
	return !z.connectionDown() && !z.yield.Blocked() && z.runtimeReady(z.comm, z.work) && z.wechat.Mode() == "auto" && z.permitted(t)
}

// Preserve old receipts exactly during replay. Once live, an ambiguous
// group request must not reach the assistant or generate a delivery.
func (z *zoneSession) unverifiedGroup(t *zoneTurn) bool {
	return t != nil && !z.legacyV35 && t.unverifiedGroupSender
}

// A batch closed by /pause may wait in the queue. Acting on it or
// presenting a delivery still requires an active automatic session.
func (z *zoneSession) permitted(t *zoneTurn) bool {
	if t == nil || z.unverifiedGroup(t) {
		return false
	}
	route, e := z.chatRoutes().Resolve(z.comm, t.peer, t.member)
	return e == nil && route.WorkID == t.work && route.CommID == z.comm && t.work == z.work
}
func (z *zoneSession) accept(r wxbridge.Result, id string) row {
	if r.ModelChanged && !z.legacyModel {
		r = z.changeModel(r, true)
	}
	out := row{"action": r.Action, "peer": r.Peer, "agent": r.Agent, "thread": r.Thread}
	if r.Inbound != nil {
		out["inbound"] = *r.Inbound
	}
	if !z.legacyCommands && (r.Action == "command" || r.Action == "reply") {
		switch r.Command {
		case "list", "status", "stop", "bridge":
			return z.dispatchCommand(r, out)
		}
	}
	if r.Action == "command" && (r.Command == "get" || r.Command == "files") {
		return z.fileCommand(r)
	}
	if r.Action != "forward" {
		if r.Reason != "" {
			out["reason"] = r.Reason
		}
		if r.Reply != "" {
			out["text"] = r.Reply
			out["to"] = r.ReplyTo
			if !z.legacyV23 && r.Action == "reply" {
				switch {
				case r.Reason == "pending":
					z.confirmationNotice("confirm-prompt", r)
				case r.Command == "confirm" || r.Command == "cancel":
					z.confirmationNotice("confirm-result", r)
				}
			}
		}
		if r.Action == "command" && (r.Command == "status" || r.Command == "stop") {
			if z.manager.Authorize(z.comm, z.work) != nil {
				return row{"action": "drop", "reason": "unavailable"}
			}
			pending := 0
			for id, t := range z.turns {
				if t.thread != r.Thread || t.agent != r.Agent {
					continue
				}
				if _, ok := z.queue.Progress(id); !ok {
					continue
				}
				pending++
				if r.Command == "stop" && z.queue.Interrupt(id) {
					z.finishActivity(t, false, "")
					z.discardTurn(id)
				}
			}
			z.wechat.SetBusy(r.Thread, z.hasReady(r.Thread))
			out["pending"] = pending
			out["action"] = "reply"
			out["to"] = r.ReplyTo
			out["text"] = fmt.Sprintf("等待处理的消息有 %d 条。", pending)
			if r.Command == "stop" {
				out["text"] = fmt.Sprintf("已取消 %d 条待处理消息。", pending)
			}
		}
		if r.Command != "" {
			out["command"] = r.Command
		}
		return out
	}
	t := &zoneTurn{work: z.work, peer: r.Peer, member: r.Sender, thread: r.Thread, agent: r.Agent}
	if !z.permitted(t) {
		return row{"action": "drop", "reason": "unavailable"}
	}
	return z.recordForward(t, r, id, out)
}

func (z *zoneSession) recordForward(t *zoneTurn, r wxbridge.Result, id string, out row) row {
	if len(z.turns) >= 64 {
		return row{"action": "drop", "reason": "queue_full"}
	}
	defer func() {
		if t.id == "" {
			t.closeTransfer()
		}
	}()
	for i, file := range r.Attachments {
		if z.legacyInbound && len(file.Data) > station.InlineBytes || len(file.Data) > 20<<20 {
			return row{"action": "drop", "reason": "inline_limit"}
		}
		if z.attachInput(t, file, i < len(r.Staged) && r.Staged[i]) != nil {
			return row{"action": "drop", "reason": "file-transfer"}
		}
	}
	if id == "" {
		z.seen++
		id = fmt.Sprintf("local-batch-%d", z.seen)
	} else {
		id = "message-" + id
	}
	receipt, e := z.queue.SubmitOnce(id, t.work, t.thread, t.agent, r.Body)
	if errors.Is(e, orca.ErrFull) && !z.legacyCommands {
		text := queueFullText(t.agent, t.member)
		if !z.legacyV21 {
			// The inline result diagnoses admission. Delivery still belongs
			// to this peer's outbox, independent of any accepted request.
			z.bridgeNotice("queue-full", text, t.peer, t.peer, t.member, t.agent, false)
		}
		return row{"action": "reply", "reason": "queue_full", "to": t.peer, "text": text}
	}
	if e != nil {
		return row{"action": "drop", "reason": e.Error()}
	}
	if receipt.Duplicate {
		return row{"action": "duplicate", "id": receipt.ID}
	}
	t.id, t.session = receipt.ID, receipt.Session
	t.trial = z.identifyPanelTrial(t, receipt.Text)
	t.chat = z.pinChat(t)
	t.choice = wxbridge.ModelChoice{Agent: z.chatEngine(t.agent, t.thread), Model: r.Model, Effort: r.Effort}
	t.groupHint = z.pinGroupHint(t)
	z.turns[t.id] = t
	if !z.legacyCommands {
		seen := r.SeenAt
		if seen.IsZero() && len(r.Attachments) == 0 {
			seen = z.now
		}
		t.dispatch.marks = wxbridge.TimingMarks{Seen: seen, Queued: z.now}
		z.admitted(t, receipt.Position)
	}
	z.wechat.SetBusy(t.thread, true)
	out["id"] = t.id
	out["work"] = receipt.Workspace
	out["comm"] = z.comm
	out["session"] = receipt.Session
	out["position"] = receipt.Position
	out["body"] = receipt.Text
	if !z.legacyMessages && r.Reply != "" && r.ReplyTo != "" && r.Sender != "" && r.ReplyTo == z.wechat.PrimaryContact() {
		out["text"], out["to"] = r.Reply, r.ReplyTo
		// Admission has already queued the group's early ack, if any.
		// Duplicate, full and rejected submissions never claim success.
		if !z.legacyV23 {
			z.confirmationNotice("confirm-sent", r)
		}
	}
	out["attachments"] = len(t.inputs)
	if len(t.inputs) > 0 {
		out["uploaded"] = len(t.inputs)
	}
	return out
}

// A confirmation slot is separate from its outbox messages. Replacing,
// cancelling or expiring the slot does not recall messages already queued.
func (z *zoneSession) confirmationNotice(kind string, r wxbridge.Result) {
	agent := ""
	if r.Sender != "" {
		if r.ReplyTo != z.wechat.PrimaryContact() || r.Peer == r.ReplyTo {
			return
		}
		agent = r.Agent
	} else if r.Peer != r.ReplyTo {
		return
	}
	z.bridgeNotice(kind, r.Reply, r.ReplyTo, r.Peer, r.Sender, agent, false)
}

func (z *zoneSession) act(ctx context.Context, q zoneInput) (row, error) {
	t := z.turns[q.ID]
	viaBackend := q.Op == "compute"
	interrupt := !z.legacyWorkflow && q.Mode == "interrupt-upload"
	background := !z.legacyWorkflow && (q.Mode == "background" || interrupt)
	if !z.legacyWorkflow && q.Mode != "" && !validBackground(q) {
		return nil, errNoTurn
	}
	if !z.authorized(t) || t.job != nil || t.guest != nil {
		return nil, errNoTurn
	}
	if t.upload != nil && (!t.upload.matches(q, t.inputs) || !validBackground(q)) {
		return nil, errNoTurn
	}
	files := t.inputs
	if q.Task == "表格查询" && len(q.Params) > 1 {
		// Keep the worker payload and resumable upload indices scoped to
		// the selected inputs. Older rejected requests keep their outcome.
		if chosen, err := querySelection(files, q.Params); err == nil {
			files = chosen
		} else if !z.replaying {
			return nil, errNoTurn
		}
	}
	if interrupt && !canInterruptUpload(q, files) {
		return nil, errNoTurn
	}
	if viaBackend {
		p, ok := z.queue.Progress(q.ID)
		if !ok || p.Phase != "sent" || !t.canCompute || q.Task == "" {
			return nil, errNoTurn
		}
	} else if !z.queue.Ready(q.ID) {
		return nil, errNoTurn
	}
	if len(t.inputs) > 0 && z.manager.AuthorizeFiles(z.comm, t.work) != nil {
		return nil, errNoTurn
	}
	if len(q.Answer) > 65536 || strings.ContainsRune(q.Answer, 0) {
		return nil, errNoTurn
	}
	if (q.Task == "") == (q.Answer == "") || q.Task == "" && len(q.Params) != 0 {
		return nil, errors.New("请提供一个工作区答复或一个固定任务")
	}
	var slot workspace.Station
	var region proto.WorkspaceRegion
	var s *localSlot
	var e error
	if q.Task != "" {
		slot, e = z.manager.RouteStation(z.comm, t.work, q.Slot)
		if e != nil {
			return nil, e
		}
		if t.upload != nil && slot.Slot != t.upload.slot {
			return nil, errNoTurn
		}
		if z.replaying && z.outcome == nil {
			return nil, errRestore
		}
		view, err := z.manager.LocaleStatus(t.work)
		if err != nil {
			return nil, err
		}
		region = proto.WorkspaceRegion{Timezone: view.Identity.Timezone, Locale: view.Identity.Locale}
		if z.replaying && z.outcome.Job.Region != nil && *z.outcome.Job.Region != region {
			return nil, errRestore
		}
		if !z.replaying {
			if s, e = z.prepareStation(ctx, slot.Slot, region); e != nil {
				return nil, e
			}
			if !background && s.guestHoldsQueue() {
				return nil, errQueueHeld
			}
		}
	}
	// Direct actions claim the queue just before run. An interrupted
	// transfer is still queued, never an uncertain terminal submission.
	if !viaBackend && q.Task == "" && !z.queue.Begin(q.ID) {
		return nil, errNoTurn
	}
	out := row{"action": "completed", "work": t.work, "id": q.ID}
	text := q.Answer
	if wxbridge.RedactSensitive(text) {
		t.withheld = true
		text = "（答复可能包含敏感信息，已暂缓投递）"
	}
	if q.Task != "" {
		var job labTask
		var attempt *uploadAttempt
		var err error
		if z.replaying {
			job = z.outcome.Job
			if !viaBackend && (job.Upload == nil || !job.Upload.Interrupted) && !z.queue.Begin(q.ID) {
				return nil, errRestore
			}
			if z.outcome.Failed {
				err = errNoTurn
			}
			z.outcome = nil
		} else {
			if z.store != nil {
				z.fenced = true
				if err = z.save(z.store, q.ID); err != nil {
					return nil, err
				}
			}
			run, cancel := context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()
			attempt = s.uploadAttempt(t, interrupt)
			attempt.request = q.ID
			if !viaBackend {
				attempt.begin = func() bool { return z.queue.Begin(q.ID) }
			}
			if paths, ok := ctx.Value(pcPreparedPaths{}).([]string); ok {
				attempt.sources = paths
				files = nil
			}
			job, err = s.executeFixed(run, background, attempt, q.Task, files, q.Params...)
			job.Receipt.limitPreview()
			if err != nil {
				job.Receipt = nil
			} else if !job.taskOutput(nil, background) {
				job.Receipt, job.File, job.Text, err = nil, nil, "", errSlotJob
			}
			snapshot := s.lastStatus()
			job.Status = &snapshot
			received := s.region
			job.Region = &received
			if z.history != nil {
				z.outcome = &recordedJob{Job: job, Failed: err != nil}
			}
		}
		if job.Status != nil {
			z.captureStation(t.work, slot.Slot, job.Status)
		}
		if job.Region != nil {
			out["region"] = *job.Region
		}
		out["slot"], out["task"], out["job"], out["requests"] = slot.Slot, job.Task, job.ID, job.Trace
		if job.ReceiverProcess {
			out["receiver_process"] = true
			out["resumed_blocks"] = job.Reused
		}
		if receipt := job.Upload; receipt != nil {
			if !receipt.valid(files) || receipt.Restarted && t.upload == nil {
				return nil, errRestore
			}
			out["upload"], out["trace"] = *receipt, job.Trace
			if receipt.Interrupted {
				if err == nil || job.ID != "" || job.File != nil || job.Text != "" || !preRunTrace(job.Trace) {
					return nil, errRestore
				}
				t.keepUpload(q, slot.Slot, s, attempt, *receipt)
				delete(out, "job")
				out["action"] = "interrupted"
				return out, nil
			}
		}
		t.upload = nil
		if !z.legacyWorkflow {
			z.remember(t, slot.Slot, job)
		}
		if err == nil && !job.taskOutput(out, background) {
			return nil, errRestore
		}
		if background && err == nil {
			return z.startStationJob(t, job, viaBackend, out)
		}
		if err == nil && job.taskFailure() {
			out["state"] = job.State
			if job.State == "cancelled" {
				out["action"], text = "cancelled", "算力任务已取消。"
			} else {
				out["action"], text = "failed", stationFailure(job, out)
			}
		} else if err != nil {
			text = stationFailure(job, out)
			out["action"] = "failed"
		} else {
			text = job.Text
			if job.File != nil && z.publish(t, job.File) != nil {
				text = "文件未能发布到当前会话。"
				out["action"] = "failed"
			}
		}
	}
	return z.finishStationTurn(t, viaBackend, out, text)
}

func (z *zoneSession) finishStationTurn(t *zoneTurn, viaBackend bool, out row, text string) (row, error) {
	if viaBackend {
		t.inputs = nil
		t.canCompute = false
		if t.managed() {
			t.stationAnswer = text
		}
		out["result"] = text
		return out, nil
	}
	var completionErr error
	if z.legacyReply {
		completionErr = z.queue.Complete(t.id, text)
	} else {
		completionErr = t.terminal.CompleteReply(z.queue, t.id, text)
	}
	if e := completionErr; e != nil {
		return nil, e
	}
	if t.output != nil {
		t.stationReceipt = text
	}
	z.completed(t, true)
	t.inputs = nil
	z.wechat.SetBusy(t.thread, z.hasReady(t.thread))
	return out, nil
}
func (z *zoneSession) hasReady(thread string) bool {
	for id, t := range z.turns {
		if _, waiting := z.queue.Progress(id); t.thread == thread && waiting {
			return true
		}
	}
	return false
}
func (z *zoneSession) deliver(q zoneInput) (row, error) {
	if q.Op == "verify-delivery" && strings.HasPrefix(q.ID, "claim-") {
		return z.confirmClaim(q)
	}
	if q.Op == "dispatch-peek" || (q.Op == "ack" || q.Op == "verify-delivery") && strings.HasPrefix(q.ID, "notice-") {
		return z.dispatchDelivery(q)
	}
	msg, ok := z.nextReply()
	if !ok {
		return nil, errNoTurn
	}
	t := z.turns[msg.RequestID]
	if !z.authorized(t) || t.agent != msg.Agent || t.work != msg.Workspace || t.thread != msg.Sender {
		return nil, errNoTurn
	}
	// A file channel can be revoked between peek and acknowledgment.
	// Keep the pending receipt until the channel is available again.
	if (t.output != nil || t.decision != nil) && z.manager.AuthorizeFiles(z.comm, t.work) != nil {
		return nil, errNoTurn
	}
	if q.Op == "ack" || q.Op == "verify-delivery" {
		if !t.presented || q.ID != msg.ID || t.dispatch.cursor.started {
			return nil, errNoTurn
		}
		if q.Op == "verify-delivery" {
			if result, e := z.confirmDelivery(q, t, msg.Text); result != nil || e != nil {
				return result, e
			}
		}
		if !z.ackReply(msg.ID) {
			return nil, errNoTurn
		}
		if t.output != nil {
			z.recordFile(t.peer, t.output.Name, "sent", false)
		}
		z.measureText(t.dispatch.carried)
		z.dispatch.lastOut = z.now
		z.discardTurn(msg.RequestID)
		return row{"action": "ack", "id": msg.ID}, nil
	}
	parts, truncated := z.splitReply(msg.Text, t)
	out := row{"action": "outbox", "id": msg.ID, "request": msg.RequestID, "to": t.peer, "parts": parts, "truncated": truncated}
	if t.output != nil || t.decision != nil {
		if !t.presented {
			ready, e := z.download(t)
			if e != nil {
				return nil, e
			}
			if !ready {
				return row{"action": "waiting", "request": msg.RequestID}, nil
			}
		}
		out["downloaded"] = true
	}
	if t.decision != nil {
		out["file"] = *t.decision
		if t.decision.Status == "offered" {
			out["parts"] = append(parts, t.offerText())
		}
	}
	if t.output != nil {
		out["attachment"] = t.output
	}
	if t.dispatch.cursor.started {
		out["index"] = t.dispatch.cursor.index
		out["parts"] = out["parts"].([]string)[t.dispatch.cursor.index:]
	}
	t.legacySplit = t.legacySplit || z.legacyStorage
	t.presented = true
	return out, nil
}

func (z *zoneSession) step(ctx context.Context, q zoneInput) (row, error) {
	if q.TreeEvents != nil && (z.legacyV32 || !validPCTreeRequest(q)) {
		return nil, errNoTurn
	}
	if q.Op == "station-link" || q.PairID != "" {
		return z.stationLink(q)
	}
	if q.PC != nil || q.Op == "assistant-pc" {
		return nil, errNoTurn
	}
	if !z.legacyPair {
		// An intake can move time while the bridge mutex is held. Publish
		// changed readiness after the callback has returned.
		defer z.publishPairing()
	}
	if q.Op == "host-features" {
		return z.hostFeatures(q)
	}
	if q.Op == "mode-status" || q.Op == "mode-poll" || q.Op == "bridge-pause" {
		if z.legacyMode {
			return nil, errNoTurn
		}
		return z.modeEvent(q)
	}
	if q.Pair != nil || q.Op == "pair-status" || q.Op == "pair-fixture" {
		return z.pairEvent(q)
	}
	if q.Op == "xfer-sweep" || q.Days != 0 && q.Op != "advance" {
		if q.Op != "xfer-sweep" || z.legacyArchive {
			return nil, errNoTurn
		}
		return z.xferSweep(ctx, q)
	}
	if q.Op == "seen-load" || q.Op == "seen-export" || q.Seen != nil {
		return z.seenEvent(q)
	}
	if q.Op == "calibrate" || q.Op == "calibration" || q.Calibration != nil {
		return z.calibrationEvent(q)
	}
	if q.Op == "assistant" || q.Op == "assistant-status" || q.Assistant != nil {
		return z.assistantEvent(q)
	}
	if q.Op == "bridge-watch" || q.Op == "bridge-describe" {
		return z.watchEvent(q)
	}
	if q.Op == "bridge-tick" || q.Op == "bridge-status" || q.Op == "bridge-status-file" {
		return z.loopEvent(ctx, q)
	}
	if q.Tick != nil || q.Interrupted != nil && q.Op != "lost-input" || q.Index != 0 && q.Op != "drain" && q.Op != "unsent" || q.Op != "workspace-output" && q.Output != nil || q.Op != "yield" && q.Yield != nil || q.Op != "stations" && q.Stations != nil || q.Op != "diagnose" && q.Diagnostic != nil || q.Op != "verify-delivery" && q.Op != "drain" && q.Delivery != nil || q.Op != "panel-api" && q.API != nil || q.Op != "admin" && q.Admin != nil || q.Op != "backend" && q.Backend != nil || q.Op != "observe" && q.Panel != nil {
		return nil, errNoTurn
	}
	if q.Op == "lost-jobs" {
		return z.replayLostJobs(q)
	}
	if q.Op == "auto-recover" {
		return z.autoRecover(ctx, q)
	}
	if q.Op == "yield" {
		if z.wechat == nil || q.Yield == nil || q.Message != nil || q.Task != "" || q.Answer != "" || q.ID != "" || q.Roster != nil || q.Seconds != 0 || len(q.Params) > 0 {
			return nil, errNoTurn
		}
		state, e := z.yield.Step(z.now, *q.Yield)
		if e != nil {
			return nil, e
		}
		// The bridge also gates pending batches. A route switch may have
		// refreshed it while held. Recheck the current grants on release,
		// abandon and timeout without changing the operator's mode.
		z.wechat.SetReady(z.ingressReady())
		return row{"action": "yield", "state": state}, nil
	}
	if z.wechat == nil {
		switch q.Op {
		case "admin", "panel-api", "diagnose", "use-comm", "stations":
		case "advance":
			if z.legacyPair || !z.hasPairTimers() {
				return nil, errNoTurn
			}
		case "status":
			return row{"action": "status", "comm": "", "work": "", "pending": 0, "slot": 0, "linked": false, "files": false, "mode": ""}, nil
		default:
			return nil, errNoTurn
		}
	}
	switch q.Op {
	case "pc-get":
		if pcTreeMode(q.Mode) {
			return z.pcGetTree(ctx, q)
		}
		return z.pcGet(ctx, q)
	case "archive-list", "archive-read":
		return z.archiveEvent(q)
	case "drain", "unsent", "delivery-status":
		return z.deliveryEvent(q)
	case "lost-input":
		return z.lostInput(q)
	case "runtime-status":
		return z.runtimeStatus(ctx, q)
	case "workspace-output":
		return z.workspaceOutput(ctx, q)
	case "use-comm", "stations":
		return z.hostAction(q)
	case "diagnose", "verify-delivery":
		if q.Message != nil || q.Mode != "" || len(q.Params) > 0 || q.Sequence != 0 || q.Zone != "" || q.Roster != nil || q.Answer != "" || q.Task != "" || q.Slot != 0 || q.Seconds != 0 {
			return nil, errNoTurn
		}
		if q.Op == "diagnose" {
			if q.ID != "" {
				return nil, errNoTurn
			}
			return diagnose(q.Diagnostic)
		}
		return z.deliver(q)
	case "admin", "panel-api":
		if q.Op == "admin" && q.Admin == nil || q.Op == "panel-api" && q.API == nil || q.Message != nil || q.ID != "" || q.Mode != "" || len(q.Params) != 0 || q.Sequence != 0 || q.Zone != "" || q.Roster != nil || q.Answer != "" || q.Task != "" || q.Slot != 0 || q.Seconds != 0 {
			return nil, errNoTurn
		}
		if q.API != nil {
			if !z.legacyPair && z.pairBusy(q.API) {
				return panelFailure(409, "BUSY", 0), nil
			}
			// HTTP preconditions are transient. Replays and unmarked
			// clients use only the original panel request.
			expected, _ := ctx.Value(stationEditContext{}).(*workspace.PanelStationEdit)
			result := z.panelAPIWithEdit(q.API, expected)
			if q.API.Method == "POST" && (expected == nil || result["ok"] == true) {
				z.prunePairs()
			}
			return result, nil
		}
		result := z.admin(q.Admin)
		z.prunePairs()
		return result, nil
	case "interrupted":
		if !z.replaying {
			return nil, errNoTurn
		}
		return z.interrupted(q.ID)
	case "backend":
		t := z.turns[q.ID]
		if q.Backend == nil || !z.authorized(t) || t.job != nil || t.upload != nil || t.managed() || q.Task != "" || q.Message != nil || q.Answer != "" || len(q.Params) > 0 {
			return nil, errNoTurn
		}
		if len(t.inputs) > 0 && z.manager.AuthorizeFiles(z.comm, t.work) != nil {
			return nil, errNoTurn
		}
		// Only the backend event contains an independently observed echo.
		// The assistant and bridge-tick fixtures make their own short key.
		frame := *q.Backend
		if !z.legacyEcho && q.observedEcho() {
			frame = frame.WithEchoComparison(wxbridge.ComparisonText)
		}
		next, e := z.backendStep(t, frame, false)
		if e != nil {
			return nil, e
		}
		z.usedEcho = next.EchoChanged
		t.manualBackend = true
		return row{"action": "backend", "id": q.ID, "state": next}, nil
	case "file-link", "file-unlink":
		enable := q.Op == "file-link"
		if e := z.allowFiles(enable); e != nil {
			return nil, e
		}
		return row{"action": q.Op, "enabled": enable}, nil
	case "roster", "zone-status", "zone-stop", "zone-start", "station-mode":
		return z.control(q)
	case "recover":
		if z.hasPendingJob() {
			return nil, errNoTurn
		}
		return z.recoverQueue(nil)
	case "status":
		slot, _ := z.manager.SelectStation(z.work, 0)
		return row{"action": "status", "work": z.work, "comm": z.comm, "mode": z.wechat.Mode(), "linked": z.manager.Authorize(z.comm, z.work) == nil, "files": z.manager.AuthorizeFiles(z.comm, z.work) == nil, "slot": slot.Slot, "pending": len(z.turns), "notices": len(z.dispatch.notes)}, nil
	case "mode":
		if !z.legacyMode && q.Sequence > 1<<63-1 || !z.wechat.SetMode(q.Mode, q.Sequence) {
			return nil, errors.New("无效或过时的模式请求")
		}
		z.controlMode, z.controlSeq = q.Mode, int64(q.Sequence)
		return row{"action": "mode", "mode": z.wechat.Mode()}, nil
	case "unlink":
		if e := z.manager.DisableLink(z.comm); e != nil {
			return nil, e
		}
		z.wechat.SetReady(false)
		delete(z.pairs.byID, z.comm)
		return row{"action": "unlinked"}, nil
	case "link":
		if z.legacyPair {
			if e := z.manager.EnableLink(z.comm); e != nil {
				return nil, e
			}
			if e := z.manager.Pair(z.comm); e != nil {
				return nil, e
			}
		} else if e := z.manager.ConnectLink(z.comm); e != nil {
			return nil, e
		}
		z.prunePairs()
		z.wechat.SetReady(z.ingressReady())
		return row{"action": "linked"}, nil
	case "select":
		if e := z.selectStation(ctx, q.Slot); e != nil {
			return nil, e
		}
		return row{"action": "selected", "slot": q.Slot}, nil
	case "message", "observe":
		if q.Op == "message" && (q.Message == nil || q.Message.ID == "" || len(q.Message.ID) > 96) || q.Op == "observe" && q.Message != nil || q.Task != "" || q.Answer != "" || len(q.Params) != 0 {
			return nil, errors.New("无效的消息事件")
		}
		// A synthetic bubble is the message-reading part of a bridge round.
		if q.Op == "message" && !z.legacyMode && (z.controlMode != "" || z.hasModeTree() || z.modeRead != nil) {
			z.pollControlMode("")
		}
		if !z.ingressReady() || z.connectionIdle() {
			return row{"action": "drop", "reason": "unavailable"}, nil
		}
		raw, err := z.hostControlJSON(z.comm)
		if err != nil {
			return nil, errNoTurn
		}
		if string(raw) != z.roster {
			if z.reloadRoster(raw) != nil {
				return nil, errNoTurn
			}
			z.roster = string(raw)
			if x := z.loop.connection; x != nil {
				z.wechat.SetConnection(x.active)
			}
		}
		if q.Op == "observe" {
			return z.panel(q.ID, q.Panel)
		}
		if q.Message.Attachment != nil && z.manager.AuthorizeFiles(z.comm, z.work) != nil {
			return row{"action": "drop", "reason": "file-link"}, nil
		}
		fault := !z.legacyDelivery && q.Mode == "handle-error"
		if fault || z.store != nil && !z.replaying {
			mark, ok := z.wechat.MarkInflight(z.now, *q.Message)
			if ok && z.store != nil && !z.replaying {
				if e := z.saveInput(&interruptedInput{Mark: mark, ID: q.Message.ID}); e != nil {
					return nil, e
				}
			}
			if fault {
				if !ok || !z.wechat.ConsumeInflight(mark, q.Message.ID) {
					return nil, errNoTurn
				}
				notice := z.wechat.InflightError(mark)
				return row{"action": "handle-error", "notified": z.notifyIntake(notice), "refresh": notice.Reset}, nil
			}
		}
		z.bindIntake()
		incoming := z.wechat.HandleSelected(z.now, *q.Message)
		if !z.legacyModel && q.Mode == "close-failed" && incoming.ModelChanged {
			incoming = z.changeModel(incoming, false)
		}
		return z.terminalCommand(incoming, q.Message.ID, q.Mode), nil
	case "advance":
		if q.Days != 0 {
			if z.legacyArchive || q.Days < 1 || q.Days > 365 || !reflect.DeepEqual(q, zoneInput{Op: "advance", Mode: "offline", Days: q.Days}) {
				return nil, errNoTurn
			}
			// Model an idle interval without inventing intermediate polls.
			z.now = z.now.Add(time.Duration(q.Days) * 24 * time.Hour)
			if !z.legacyPair {
				z.restartPairing()
			}
			z.expireStations()
			z.expireOffers()
			return row{"action": "advanced", "days": q.Days}, nil
		}
		if q.Mode != "" && q.Mode != "unread" {
			return nil, errNoTurn
		}
		if q.Seconds < 1 || q.Seconds > 3600 {
			return nil, errors.New("时间增量超出范围")
		}
		z.elapse(time.Duration(q.Seconds) * time.Second)
		z.publishPairing()
		z.expireStations()
		z.expireOffers()
		rows := []row{}
		if z.wechat == nil || z.yield.Blocked() || !z.runtimeReady(z.comm, z.work) {
			return row{"action": "flushed", "items": rows}, nil
		}
		if z.outputs != nil && z.ingressReady() {
			z.pollOutputs(ctx)
		}
		for _, r := range z.wechat.FlushPending(z.now, false, q.Mode == "unread") {
			rows = append(rows, z.accept(r, ""))
		}
		return row{"action": "flushed", "items": rows}, nil
	case "jobs":
		return z.jobs(ctx, q)
	case "wait", "cancel":
		return z.stationAction(ctx, q)
	case "vm-files":
		return z.vmFileEvent(ctx, q)
	case "pc-image-batch":
		return z.pcImageRun(ctx, q)
	case "act", "compute":
		return z.act(ctx, q)
	case "peek", "dispatch-peek", "ack":
		return z.deliver(q)
	default:
		return nil, errors.New("不支持的离线事件")
	}
}
func runZones(ctx context.Context, r io.Reader, w io.Writer, tools ...string) error {
	return runZoneStream(ctx, r, w, false, tools...)
}
func runZoneStream(ctx context.Context, r io.Reader, w io.Writer, history bool, tools ...string) error {
	return streamWithHost(ctx, r, w, history, false, tools...)
}

func streamWithHost(ctx context.Context, r io.Reader, w io.Writer, history, empty bool, tools ...string) error {
	var z *zoneSession
	var e error
	config, live := ctx.Value(orcaCLIKey{}).(orcaLaunch)
	if live && (history || empty || len(tools) != 0 || ctx.Value(zoneVMFiles{}) == true) {
		return errNoTurn
	}
	if empty {
		z = newZoneHost(workspace.New())
	} else {
		z, e = newZonesLaunch(!history && ctx.Value(zoneVMFiles{}) == true, config)
		if e != nil {
			return e
		}
	}
	defer func() { z.close() }()
	if history {
		z.history = &zoneHistory{Version: 1, QueueClock: true, Epoch: z.now.UTC(), Empty: empty}
		z.now = z.history.Epoch
	}
	z.processes = ctx.Value(stationProcesses{}) == true
	if live {
		if config.targets != nil {
			e = z.bindOrcaTargets(ctx, config.client, *config.targets)
		} else {
			e = z.bindOrcaAt(ctx, config.client, config.worktree)
		}
		if e != nil {
			return e
		}
	}
	if len(tools) == 1 {
		z.tools = stationToolset{dir: tools[0]}
	}
	in := bufio.NewScanner(r)
	// Only output bodies and a first resume may exceed ordinary event limits.
	limit, normal := outputEventLimit, 28<<20
	if history {
		limit, normal = storedWireLimit, 6<<20
	}
	in.Buffer(make([]byte, 4096), limit)
	first := true
	out := json.NewEncoder(w)
	for in.Scan() {
		var q zoneInput
		var result row
		if e = station.DecodeStrict(in.Bytes(), &q); e != nil {
			e = errors.New("输入的事件格式不正确")
		} else if q.Op == "resume" && history && first {
			var restored *zoneSession
			restored, e = restoreZones(ctx, q.Snapshot)
			if e == nil {
				restored.tools = z.tools
				restored.processes = z.processes
				z.close()
				z = restored
				result = row{"action": "resumed", "pending": len(z.turns)}
			}
		} else if !q.fitsLine(len(in.Bytes()), normal) &&
			!(z.vmEnabled && q.Op == "assistant-pc" && q.PC.isScript() && len(in.Bytes()) <= (1<<20)+4096) {
			e = errRestore
		} else {
			result, e = z.event(ctx, q)
		}
		// A failed cold start must never fall through to a fresh roster.
		fatal := first && history && e != nil
		first = false
		if e != nil {
			result = row{"action": "error", "error": e.Error()}
		}
		if e = out.Encode(result); e != nil {
			return e
		}
		if fatal {
			return errRestore
		}
	}
	return in.Err()
}

func (z *zoneSession) prepareStation(ctx context.Context, slot int, region proto.WorkspaceRegion) (*localSlot, error) {
	var e error
	s := z.slots[slot]
	if s != nil && s.disconnected() {
		if z.stationInUse(slot) {
			return nil, errors.New("站端已断开，先按原任务编号确认未领取的结果")
		}
		s.close()
		delete(z.slots, slot)
		s = nil
	}
	if s == nil {
		if z.supervised != nil {
			s, e = z.supervised.open(z.address(slot))
		} else {
			s, e = z.openStation()
		}
		if e != nil {
			return nil, errors.New("站端没有就绪")
		}
		if s.vmEnabled {
			cfg, err := z.manager.ComputeStatus(z.work)
			if err != nil || s.gateway.SetLocalVMFileTiers(cfg.Set) != nil {
				s.close()
				return nil, errNoTurn
			}
		}
		if err := z.configureDesktop(s, slot); err != nil {
			s.close()
			return nil, errNoTurn
		}
		z.slots[slot] = s
	}
	if e = s.configure(ctx, region); e != nil {
		if !z.stationInUse(slot) {
			s.close()
			delete(z.slots, slot)
		}
		return nil, e
	}
	return s, nil
}
