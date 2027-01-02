package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"time"
	"wscompute/orca"
	"wscompute/station"
	"wscompute/workspace"
	"wscompute/wxbridge"
)

// Optional, bounded transcript of synthetic events on stdin/stdout. Keep
// private. The checksum detects accidental damage, not hostile edits.
const historyLimit = 4 << 20
const historyCount = 512
const zoneRevision = 44

type recordedJob struct {
	Tree *pcTreeReceipt `json:"Tree,omitempty"`
	// Original revision 18 cancellations had no terminal status line.
	CancelLine  bool `json:"CancelLine,omitempty"`
	Job         labTask
	Failed      bool
	Members     []labTask `json:"Members,omitempty"`
	ImageStates []string  `json:"ImageStates,omitempty"`
}
type zoneRecord struct {
	// Older snapshots used different stop semantics. Replay their original
	// receipts without changing how a subsequent live command is handled.
	Dispatch bool `json:"Dispatch,omitempty"`
	// Same revision as existing 18 histories. Only a step that actually
	// changed dispatch wording or queue order carries this opt-in marker.
	DispatchDetail bool `json:"DispatchDetail,omitempty"`
	AllSlots       bool `json:"AllSlots,omitempty"`
	// Older responses could enqueue a missing-file notice for an attachment
	// carried by that same reply. Replay the historical queue as recorded.
	ReturnedNames bool `json:"ReturnedNames,omitempty"`
	// Only an answer which actually queued the plain private hint opts in.
	// Earlier revision 44 replies must retain their original queue sequence.
	MissingChannel bool `json:"MissingChannel,omitempty"`
	// An old after-screen may include the prompt as reply text. Only
	// responses changed by common.squash opt in to the new comparison.
	UnicodeEcho bool `json:"UnicodeEcho,omitempty"`
	// A lost group mention used an unbound short warning before this flag.
	MentionNotice bool `json:"MentionNotice,omitempty"`
	// First durable operation after adopting an older pending warning.
	MentionUpgrade bool `json:"MentionUpgrade,omitempty"`
	// Only an actual background scan changes a paused clock event.
	// Old transcripts keep their original poller and queue positions.
	PausedOutputs bool `json:"PausedOutputs,omitempty"`
	// Older drains treated pending connection and group confirmation
	// prompts as notices. Only a second definite failure changes state.
	RecoveryFailure bool `json:"RecoveryFailure,omitempty"`
	// List extraction changed, but older screenshots must select the same chat.
	ListNames   bool `json:"ListNames,omitempty"`
	GatewayPoll bool `json:"GatewayPoll,omitempty"`
	// Revision 44 records an interrupted group-only intake from an
	// unindexed native host seed, before the first event (if any).
	// Revision 43 binds group model guidance to the original member and
	// primary recipient, and retains the last reply across model switches.
	// Revision 42 archives unsuccessful private missing-file messages and
	// records actual reads even when the message gate declines to forward.
	// Revision 41 reports a lost private screen without receiving a message
	// and uses processing time for confirmation deadlines and group limits.
	// Revision 40 preserves fixed-task observations and deferred progress text.
	// Revision 36 restores native sending receipts on their saved offline pane.
	// Revision 35 separates visual identity from copied text, handles a
	// missing first copy and normalizes configured group nicknames.
	// Revision 30 records the two independent writes of a mode poll.
	Mode *modeReading `json:"Mode,omitempty"`
	// Revision 29 tracks observed communication services separately from pairing.
	// Revision 28 binds recursive downloads to the selected extraction and its private turn.
	// Revision 27 preserves first-seen media timestamps, reports unavailable
	// nested file mentions, and allows successive ZIP result selections.
	// Revision 26 retries private image copies and reapplies bridge controls on roster sync.
	// Revision 25 queues ordinary text replies except immediate pause feedback.
	// Revision 24 separates OCR notices from the forwarded message.
	// Revision 23 drops legacy unaddressed text when more than one peer is configured.
	// Revision 22 queues refusal notices and clears old observations on a fresh pairing.
	// Revision 21 projects station badges and records gateway transfer observations.
	// Revision 20 counts outstanding reply parts and preserves station last-seen observations.
	// Revision 19 accounts for directory output bodies separately from control events.
	// Revision 18 distinguishes download and staging failures and records detailed offer text.
	// Revision 17 enforces installation policy and separates last seen from current station status.
	// Revision 16 separates component selection from observed service application.
	// Revision 15 defers mode requests until a bridge round and preserves unchanged rosters.
	// Revision 14 rechecks pending attachments under the unified file rules.
	// Revision 13 preserves a file grant when its link is enabled again.
	// Revision 12 cleans direct replies and uses the poller's duplicate ledger.
	// Revision 11 aligns message sources, commands and retry ordering.
	// Revision 10 adds named target queues and Python-clock bridge timers.
	// Revision 9 models creation retries and the per-host pairing timer.
	PairRestart bool `json:"PairRestart,omitempty"`
	// Revision 8 validates the offline terminal calls before admission.
	// Revision 7 adds communication archives and staged output expiry.
	// Revision 6 adds calibrated observations, terminal startup and disk transfers.
	// Revision 5 adds terminal observations, lifecycle receipts and background tasks.
	// Revision 4 stages inbound files before waiting for captions.
	// Revision 3 adds model changes and local terminal observations.
	// Revision 2 adds delivery timings, diagnostics and interrupted intake.
	// Revision 1 preserves queued notices and target backoff after /停,
	// and uses full Unicode text comparison for delivery evidence.
	Revision uint8 `json:"Revision,omitempty"`
	Request  zoneInput
	Result   [32]byte
	Outcome  *recordedJob
}
type zoneHistory struct {
	Host   *hostSeed   `json:"Host,omitempty"`
	Bridge *bridgeSeed `json:"Bridge,omitempty"`
	// Native seeds precede the first event. In particular a history can
	// contain a configured bridge with no events at all.
	// Unmarked histories must retain their original turn projection.
	QueueClock     bool  `json:"QueueClock,omitempty"`
	SeedRevision   uint8 `json:"SeedRevision,omitempty"`
	Empty          bool  `json:"Empty,omitempty"`
	Version        int
	Epoch          time.Time
	Events         []zoneRecord
	StationPolls   []panelReading `json:"StationPolls,omitempty"`
	used           int
	outputBytes    int
	encodedOutputs int
	full           bool
}

var errRestore = errors.New("恢复记录无效或与当前版本不一致")

func (q zoneInput) observedEcho() bool {
	return q.Op == "backend" && q.Backend != nil && q.Backend.Kind == "after"
}

func (q zoneInput) outputClock() bool {
	return q.Op == "bridge-tick" && q.Tick != nil ||
		q.Op == "advance" && (q.Mode == "" || q.Mode == "unread")
}

func (q zoneInput) hasDrainReceipt() bool {
	return q.Op == "drain" || q.Op == "bridge-tick" && q.Tick != nil && q.Tick.Receipt != nil
}

func rowHash(v row) [32]byte {
	b, _ := json.Marshal(v)
	return sha256.Sum256(b)
}

// An interrupted recursive GET returns only attempted members. Bind its
// full listing, including the unattempted tail, and the normalized source
// and destination arguments to the same receipt as the visible result.
func (rec zoneRecord) resultHash(result row) [32]byte {
	// A completed transition need not contain the reply itself. Bind the
	// comparison choice even before the first peek at the outbox.
	if rec.UnicodeEcho {
		result = row{"unicodeEcho": true, "result": result}
	}
	// The immediate answer can be identical with or without a queued hint.
	// Bind the opt-in even if the user hasn't peeked at that hint yet.
	if rec.MissingChannel {
		result = row{"missingChannel": true, "result": result}
	}
	if rec.MentionUpgrade {
		result = row{"mentionUpgrade": true, "result": result}
	}
	if rec.MentionNotice {
		result = row{"mentionNotice": true, "result": result}
	}
	if rec.PausedOutputs {
		// A first stability scan usually leaves the visible result
		// unchanged. Bind the actual clock input as well as the opt-in.
		result = row{"pausedOutputs": true, "request": rec.Request, "result": result}
	}
	if rec.RecoveryFailure {
		// The receipt still says "failed" even if no archive was kept.
		result = row{"recoveryFailure": true, "request": rec.Request, "result": result}
	}
	// Different rosters and station limits can yield identical change counts.
	// Bind the normalized observation to the receipt, including failed writes.
	if rec.Revision >= 34 && rec.Request.Op == "admin" && rec.Request.Admin != nil {
		a := rec.Request.Admin
		if len(a.Argv) == 1 && a.Argv[0] == "fw-compat" {
			if poll, err := parseCompatPoll(a.Payload); err == nil && poll.HostLimits != nil {
				return rowHash(row{"request": rec.Request, "result": result})
			}
		}
	}
	if rec.Revision >= 33 && rec.Outcome != nil && rec.Outcome.Tree != nil {
		return rowHash(row{"request": rec.Request, "tree": rec.Outcome.Tree, "result": result})
	}
	return rowHash(result)
}

func (h *zoneHistory) append(rec zoneRecord) {
	if h.full {
		return
	}
	if len(h.Events) >= historyCount || sensitiveRecord(rec) || !h.charge(rec) {
		h.full = true
		h.Events = nil
		return
	}
	h.Events = append(h.Events, rec)
}

func (h *zoneHistory) checkpoint() (row, error) {
	if h.full {
		return nil, errors.New("会话超过容量或含受限内容，不能导出快照")
	}
	data, err := json.Marshal(h)
	if err != nil || len(data) > historyLimit+h.encodedOutputs || len(data) > historyWireLimit {
		return nil, errRestore
	}
	sum := sha256.Sum256(data)
	return row{"action": "checkpoint", "snapshot": append(sum[:], data...)}, nil
}

// Rebuild from recorded outcomes. Never resubmit work or reopen
// station directories while restoring a transcript.
func restoreZones(ctx context.Context, blob []byte) (*zoneSession, error) {
	return restoreZonesChecked(ctx, blob, nil)
}

// A full backup carries both the transcript and the old native projection.
// Validate them together before converting the final old channel bindings.
func restoreZonesChecked(ctx context.Context, blob []byte, verify func(*zoneSession) bool) (*zoneSession, error) {
	if len(blob) <= 32 || len(blob) > historyWireLimit+32 || [32]byte(blob[:32]) != sha256.Sum256(blob[32:]) {
		return nil, errRestore
	}
	var h zoneHistory
	if station.DecodeStrict(blob[32:], &h) != nil || h.Version != 1 || h.Epoch.IsZero() || len(h.Events) > historyCount {
		return nil, errRestore
	}
	if h.SeedRevision != 0 && (h.SeedRevision < 10 || h.SeedRevision > zoneRevision || h.Host == nil && h.Bridge == nil) {
		return nil, errRestore
	}
	var z *zoneSession
	if h.Host != nil {
		if h.Empty || h.Bridge != nil {
			return nil, errRestore
		}
		if !h.chargeSeed() {
			return nil, errRestore
		}
		var e error
		z, e = restoreNativeHost(ctx, h.Host, h.Epoch, h.SeedRevision, !h.QueueClock)
		if e != nil {
			return nil, errRestore
		}
	} else if h.Empty {
		z = newZoneHost(workspace.New())
	} else {
		var e error
		z, e = newZones()
		if e != nil {
			return nil, e
		}
	}
	z.processes = ctx.Value(stationProcesses{}) == true
	z.now = h.Epoch
	if !h.QueueClock && h.Host == nil {
		z.legacyClock = true
		for _, r := range z.routes {
			r.activity = orca.LegacyActivityLedger()
		}
	}
	z.replaying = true
	z.legacyV19 = h.SeedRevision < 20
	z.legacyV20 = h.SeedRevision < 21
	z.legacyV21 = h.SeedRevision < 22
	z.legacyV22 = h.SeedRevision < 23
	z.legacyV23 = h.SeedRevision < 24
	z.legacyV24 = h.SeedRevision < 25
	z.legacyV25 = h.SeedRevision < 26
	z.legacyV26 = h.SeedRevision < 27
	z.legacyV27 = h.SeedRevision < 28
	z.legacyV30 = h.SeedRevision < 31
	z.legacyV31 = h.SeedRevision < 32
	z.legacyV32 = h.SeedRevision < 33
	z.legacyV33 = h.SeedRevision < 34
	z.legacyV34 = h.SeedRevision < 35
	z.legacyV35 = h.SeedRevision < 36
	z.legacyV36 = h.SeedRevision < 37
	z.legacyV37 = h.SeedRevision < 38
	z.legacyV38 = h.SeedRevision < 39
	z.legacyV41 = h.SeedRevision < 42
	z.legacyV42 = h.SeedRevision < 43
	if h.Bridge != nil {
		z.legacyConnection = h.SeedRevision < 10
		z.legacyMode = h.SeedRevision < 15
		z.legacyFiles = h.SeedRevision < 14
		if h.Empty || !h.chargeSeed() || z.loadNativeRoute(h.Bridge, false, h.SeedRevision) != nil {
			z.close()
			return nil, errRestore
		}
	}
	currentMode := h.SeedRevision >= 15
	currentComponents := h.SeedRevision >= 16
	currentOutput := h.SeedRevision >= 18
	currentCapacity := h.SeedRevision >= 19
	currentV20 := h.SeedRevision >= 20
	currentV21 := h.SeedRevision >= 21
	currentV22 := h.SeedRevision >= 22
	currentV23 := h.SeedRevision >= 23
	currentV24 := h.SeedRevision >= 24
	currentV25 := h.SeedRevision >= 25
	currentV26 := h.SeedRevision >= 26
	currentV27 := h.SeedRevision >= 27
	currentV28 := h.SeedRevision >= 28
	currentV29 := h.SeedRevision >= 29
	currentV30 := h.SeedRevision >= 30
	currentV31 := h.SeedRevision >= 31
	currentV32 := h.SeedRevision >= 32
	currentV33 := h.SeedRevision >= 33
	currentV34 := h.SeedRevision >= 34
	currentV35 := h.SeedRevision >= 35
	currentV36 := h.SeedRevision >= 36
	currentV37 := h.SeedRevision >= 37
	currentV38 := h.SeedRevision >= 38
	currentV39 := h.SeedRevision >= 39
	currentV40 := h.SeedRevision >= 40
	currentV41 := h.SeedRevision >= 41
	currentV42 := h.SeedRevision >= 42
	currentV43 := h.SeedRevision >= 43
	currentV44 := h.SeedRevision >= 44
	// A failed old port move could leave paired=true. Validate old results
	// with their original semantics, but do not use that route after replay.
	var finishLegacy func() bool
	if !currentV29 && len(h.Events) > 0 && h.Events[0].Revision < 29 {
		finishLegacy = z.manager.BeginLegacyOrcaReplay()
	}
	upgradeOrca := func() {
		if finishLegacy != nil {
			if finishLegacy() {
				z.refreshBindings()
			}
			finishLegacy = nil
		}
	}
	currentStationPolicy := h.SeedRevision >= 17
	currentFiles := h.SeedRevision >= 14
	readings := h.StationPolls
	if len(readings) > len(h.Events)*24 {
		z.close()
		return nil, errRestore
	}
	h.used += panelReadingCost(readings)
	for index, rec := range h.Events {
		if ctx.Err() != nil || len(rec.Request.Snapshot) != 0 || sensitiveRecord(rec) || !rec.validOutcome() {
			z.close()
			return nil, errRestore
		}
		if rec.Revision > zoneRevision || rec.Revision < h.SeedRevision ||
			currentFiles && rec.Revision < 14 || currentMode && rec.Revision < 15 ||
			currentComponents && rec.Revision < 16 || currentStationPolicy && rec.Revision < 17 ||
			currentOutput && rec.Revision < 18 || currentCapacity && rec.Revision < 19 ||
			currentV20 && rec.Revision < 20 || currentV21 && rec.Revision < 21 ||
			currentV22 && rec.Revision < 22 ||
			currentV23 && rec.Revision < 23 || currentV24 && rec.Revision < 24 ||
			currentV25 && rec.Revision < 25 || currentV26 && rec.Revision < 26 ||
			currentV27 && rec.Revision < 27 || currentV28 && rec.Revision < 28 || currentV29 && rec.Revision < 29 ||
			currentV30 && rec.Revision < 30 || currentV31 && rec.Revision < 31 ||
			currentV32 && rec.Revision < 32 || currentV33 && rec.Revision < 33 ||
			currentV34 && rec.Revision < 34 || currentV35 && rec.Revision < 35 ||
			currentV36 && rec.Revision < 36 || currentV37 && rec.Revision < 37 ||
			currentV38 && rec.Revision < 38 || currentV39 && rec.Revision < 39 || currentV40 && rec.Revision < 40 ||
			currentV41 && rec.Revision < 41 || currentV42 && rec.Revision < 42 ||
			currentV43 && rec.Revision < 43 || currentV44 && rec.Revision < 44 ||
			rec.Revision < 35 && rec.Request.retriesMissingCopy() || !rec.validModeReading() ||
			rec.Revision < 29 && observedOrcaRequest(rec.Request) ||
			rec.Revision != 0 && !rec.Dispatch {
			z.close()
			return nil, errRestore
		}
		if (rec.DispatchDetail || rec.AllSlots || rec.ReturnedNames || rec.ListNames) && rec.Revision < 18 || rec.ListNames && !listFrame(rec.Request) ||
			rec.MissingChannel && rec.Revision < 44 ||
			rec.UnicodeEcho && (rec.Revision < 44 || !rec.Request.observedEcho()) ||
			rec.MentionUpgrade && rec.Revision < 44 ||
			rec.PausedOutputs && (rec.Revision < 44 || !rec.Request.outputClock()) ||
			rec.RecoveryFailure && (rec.Revision < 44 || !rec.Request.hasDrainReceipt()) ||
			rec.MentionNotice && (rec.Revision < 44 || rec.Request.Op != "bridge-tick" || rec.Request.Tick == nil) {
			z.close()
			return nil, errRestore
		}
		if rec.MentionUpgrade && !z.adoptOldMentions() {
			z.close()
			return nil, errRestore
		}
		z.legacyDispatch, z.usedDispatchDetail = !rec.DispatchDetail, false
		z.legacyEcho, z.usedEcho = !rec.UnicodeEcho, false
		z.legacySlotList, z.usedSlotList = !rec.AllSlots, false
		z.legacyMentions, z.usedReturnedNames = !rec.ReturnedNames, false
		z.missingChannel.expected, z.missingChannel.used = rec.MissingChannel, false
		z.legacyMentionNotice, z.usedMentionNotice = !rec.MentionNotice, false
		z.legacyPausedOutputs, z.usedPausedOutputs = !rec.PausedOutputs, false
		z.legacyRecoveryFailure, z.usedRecoveryFailure = !rec.RecoveryFailure, false
		z.legacyListNames = !rec.ListNames
		if !currentFiles && rec.Revision >= 14 {
			z.upgradePendingFiles()
			currentFiles = true
		}
		currentMode = rec.Revision >= 15
		z.legacyMode = !currentMode
		currentComponents = rec.Revision >= 16
		z.legacyComponents = !currentComponents
		if !currentStationPolicy && rec.Revision >= 17 {
			z.discardExpiredObservations()
		}
		currentStationPolicy = rec.Revision >= 17
		z.legacyStationPolicy = !currentStationPolicy
		currentOutput = rec.Revision >= 18
		z.legacyOutput = !currentOutput
		currentCapacity = rec.Revision >= 19
		z.legacyOutputCapacity = !currentCapacity
		currentV20 = rec.Revision >= 20
		z.legacyV19 = !currentV20
		currentV21 = rec.Revision >= 21
		z.legacyV20 = !currentV21
		currentV22 = rec.Revision >= 22
		z.legacyV21 = !currentV22
		if !currentV23 && rec.Revision >= 23 {
			z.discardLegacyUnaddressed()
		}
		currentV23 = rec.Revision >= 23
		z.legacyV22 = !currentV23
		currentV24 = rec.Revision >= 24
		z.legacyV23 = !currentV24
		currentV25 = rec.Revision >= 25
		z.legacyV24 = !currentV25
		currentV26 = rec.Revision >= 26
		z.legacyV25 = !currentV26
		currentV27 = rec.Revision >= 27
		z.legacyV26 = !currentV27
		currentV29 = rec.Revision >= 29
		currentV30 = rec.Revision >= 30
		currentV31 = rec.Revision >= 31
		z.legacyV30 = !currentV31
		currentV32 = rec.Revision >= 32
		z.legacyV31 = !currentV32
		currentV33 = rec.Revision >= 33
		z.legacyV32 = !currentV33
		currentV34 = rec.Revision >= 34
		z.legacyV33 = !currentV34
		currentV35 = rec.Revision >= 35
		z.legacyV34 = !currentV35
		currentV36 = rec.Revision >= 36
		z.legacyV35 = !currentV36
		currentV37 = rec.Revision >= 37
		z.legacyV36 = !currentV37
		currentV38 = rec.Revision >= 38
		z.legacyV37 = !currentV38
		currentV39 = rec.Revision >= 39
		currentV40 = rec.Revision >= 40
		currentV41 = rec.Revision >= 41
		currentV42 = rec.Revision >= 42
		currentV43 = rec.Revision >= 43
		currentV44 = rec.Revision >= 44
		z.legacyV42 = !currentV43
		z.legacyV41 = !currentV42
		z.legacyV40 = !currentV41
		z.legacyV38 = !currentV39
		if currentV29 {
			upgradeOrca()
		}
		currentV28 = rec.Revision >= 28
		z.legacyV27 = !currentV28
		z.legacyCommands = !rec.Dispatch
		z.legacyEvents = rec.Revision == 0
		z.legacyDelivery = rec.Revision < 2
		z.legacyModel = rec.Revision < 3
		z.legacyInbound = rec.Revision < 4
		z.legacyStorage = rec.Revision < 6
		z.legacyArchive = rec.Revision < 7
		z.legacyHost = rec.Revision < 8
		z.legacyPair = rec.Revision < 9
		z.legacyConnection = rec.Revision < 10
		z.legacyMessages = rec.Revision < 11
		z.legacyReply = rec.Revision < 12
		z.legacyFileLink = rec.Revision < 13
		z.legacyFiles = rec.Revision < 14
		if rec.PairRestart {
			if z.legacyPair || readOnlyZoneEvent(rec.Request) || !z.hasPairTimers() {
				z.close()
				return nil, errRestore
			}
			z.restartPairing()
		}
		z.legacyWorkflow = rec.Revision < 5
		z.outcome = rec.Outcome
		if z.legacyEvents && z.wechat != nil {
			z.wechat.SetLegacyComparison(true)
		}
		current := z.wechat
		if rec.Revision < 11 && current != nil {
			current.SetLegacyMessages(true)
		}
		if current != nil && z.legacyModel {
			current.SetLegacyModel(true)
		}
		route := z.zoneRoute
		if z.legacyConnection && route != nil {
			route.loop.cycle.SetLegacyClock(true)
			if current != nil {
				current.SetLegacyConnection(true)
			}
		}
		if z.legacyFiles {
			if current != nil {
				current.SetLegacyFiles(true)
			}
			if route != nil && route.outbound != nil {
				route.outbound.SetLegacyFiles(true)
			}
		}
		z.modeRead, z.modeUsed = rec.Mode, false
		result, e := z.step(ctx, rec.Request)
		if rec.Mode != nil && !z.modeUsed {
			z.close()
			return nil, errRestore
		}
		z.modeRead, z.modeUsed = nil, false
		if rec.GatewayPoll && (z.legacyV20 || e != nil || result["ok"] != true || !z.refreshPolledTransfers(rec.Request)) {
			z.close()
			return nil, errRestore
		}
		if z.legacyFiles {
			if current != nil {
				current.SetLegacyFiles(false)
			}
			if route != nil && route.outbound != nil {
				route.outbound.SetLegacyFiles(false)
			}
		}
		if rec.Revision < 11 && current != nil {
			current.SetLegacyMessages(false)
		}
		if z.legacyConnection && route != nil {
			route.loop.cycle.SetLegacyClock(false)
			if current != nil {
				current.SetLegacyConnection(false)
			}
		}
		if current != nil && z.legacyModel {
			current.SetLegacyModel(false)
		}
		if z.legacyEvents && current != nil {
			current.SetLegacyComparison(false)
		}
		if e != nil || z.archiveFault || z.outcome != nil || z.usedDispatchDetail != rec.DispatchDetail || z.usedSlotList != rec.AllSlots ||
			z.usedEcho != rec.UnicodeEcho ||
			z.usedPausedOutputs != rec.PausedOutputs ||
			z.usedRecoveryFailure != rec.RecoveryFailure ||
			z.usedReturnedNames != rec.ReturnedNames || z.missingChannel.used != rec.MissingChannel || z.usedMentionNotice != rec.MentionNotice ||
			!z.matchesResult(rec, result) || failedWithoutChanges(rec.Request, result) {
			z.close()
			return nil, errRestore
		}
		// Use the same record budget before and after a process restart.
		if !h.charge(rec) || len(readings) > 0 && readings[0].After == index+1 && rec.Revision < 23 ||
			!z.restorePanelReadings(&readings, index+1) {
			z.close()
			return nil, errRestore
		}
	}
	if len(readings) != 0 || len(blob) > historyLimit+32+h.encodedOutputs {
		z.close()
		return nil, errRestore
	}
	if !currentFiles {
		z.upgradePendingFiles()
	}
	z.legacyCommands = false
	z.legacyDispatch, z.usedDispatchDetail = false, false
	z.legacyEcho, z.usedEcho = false, false
	z.legacySlotList, z.usedSlotList = false, false
	z.legacyMentions, z.usedReturnedNames = false, false
	z.missingChannel.expected, z.missingChannel.used = false, false
	z.legacyMentionNotice, z.usedMentionNotice = false, false
	z.legacyPausedOutputs, z.usedPausedOutputs = false, false
	z.legacyRecoveryFailure, z.usedRecoveryFailure = false, false
	z.legacyListNames = false
	z.legacyEvents = false
	z.legacyDelivery = false
	z.legacyModel = false
	z.legacyInbound = false
	z.legacyStorage = false
	z.legacyArchive = false
	z.legacyHost = false
	z.legacyPair = false
	z.legacyConnection = false
	z.legacyMessages = false
	z.legacyReply = false
	z.legacyFileLink = false
	z.legacyFiles = false
	z.legacyMode = false
	z.legacyComponents = false
	if !currentStationPolicy {
		z.discardExpiredObservations()
	}
	z.legacyStationPolicy = false
	z.legacyOutput = false
	z.legacyOutputCapacity = false
	z.legacyV19 = false
	z.legacyV20 = false
	z.legacyV21 = false
	if !currentV23 {
		z.discardLegacyUnaddressed()
	}
	z.legacyV22 = false
	z.legacyV23 = false
	z.legacyV24 = false
	z.legacyV25 = false
	z.legacyV26 = false
	z.legacyV27 = false
	z.legacyV30 = false
	z.legacyV31 = false
	z.legacyV32 = false
	z.legacyV33 = false
	z.legacyV34 = false
	z.legacyV35 = false
	z.legacyV36 = false
	z.legacyV37 = false
	z.legacyV38 = false
	z.legacyV40 = false
	z.legacyV41 = false
	z.legacyV42 = false
	z.legacyWorkflow = false
	z.replaying = false
	z.history = &h
	z.pairs.restored = true
	// Only a live parent holding the original store lock and its station
	// channels can supply a handover. Exported snapshots always start cold.
	if pipe, ok := ctx.Value(handoverKey{}).(*workspacePipe); ok && pipe.boot.Warm {
		if err := pipe.reattach(z); err != nil {
			z.close()
			return nil, err
		}
	} else if e := z.resolveStationSnapshot(); e != nil {
		z.close()
		return nil, e
	}
	// An old backup must match its exact old projection. If no event has
	// been appended since upgrade, a second backup of the same transcript
	// can already carry the checked primary/group binding.
	verified := verify == nil || verify(z)
	if z.adoptOldMentions() {
		z.recordMentionUpgrade = true
		if !verified {
			verified = verify(z)
		}
	}
	if !verified {
		z.close()
		return nil, errHostTree
	}
	upgradeOrca()
	return z, nil
}

// Only the two known readback shapes from a1731e2 are eligible for
// compatibility. All state transitions and result hashes are still checked.
func (z *zoneSession) matchesResult(rec zoneRecord, result row) bool {
	if rec.resultHash(result) == rec.Result {
		return true
	}
	q := rec.Request
	if result["ok"] != true {
		return false
	}
	if q.Op == "admin" && q.Admin != nil {
		args := q.Admin.Argv
		if len(args) == 3 && args[0] == "compute" && args[1] == "status" {
			s, e := z.manager.SelectStation(args[2], 0)
			return e == nil && rowHash(row{"action": "admin", "ok": true, "data": s}) == rec.Result
		}
	}
	if q.Op == "panel-api" && q.API != nil && q.API.Method == "POST" {
		steps, e := workspace.PlanPanel(q.API.Method, q.API.Path, q.API.Body)
		if e == nil && len(steps) == 2 && len(steps[0].Argv) == 3 && steps[0].Argv[0] == "compute" && steps[0].Argv[1] == "stations" {
			id := steps[0].Argv[2]
			s, err := z.manager.SelectStation(id, 0)
			if err != nil {
				return rowHash(panelOK(1, z.panelCompute(id, nil))) == rec.Result
			}
			return rowHash(panelOK(2, z.panelCompute(id, &s))) == rec.Result
		}
	}
	return false
}

func (z *zoneSession) event(ctx context.Context, q zoneInput) (row, error) {
	if q.TreeEvents != nil || invalidRegistrationEvent(q) || q.PairID != "" && q.Op != "station-link" {
		return nil, errNoTurn
	}
	// A desktop prompt only needs the decision. Do not put typed or pasted
	// contents in the event journal or pass them on to another process.
	if q.Op == "bridge-pause" && q.Answer != "" {
		if len(q.Answer) > 256 {
			return nil, errNoTurn
		}
		if wxbridge.PauseConfirmed(q.Answer) {
			q.Answer = "y"
		} else {
			q.Answer = ""
		}
	}
	if q.Mode == deferredMode || q.Op == "pc-exec" || q.Op == "pc-exec-cancel" || q.Op == "pc-script" || q.Op == "pc-port" || q.Op == "pc-image-batch" || q.Op == "pc-toolchain" || q.Op == "pc-tool-wait" || q.Op == "pc-sync" || q.Op == "pc-tasks" || q.Op == "pc-vm-put" || q.Op == "pc-vm-get" || q.Op == "pc-vm-stop" ||
		q.Op == "pc-get" || q.Op == "pc-put" || q.Op == "pc-run" || q.Op == "pc-mv" || q.Op == "pc-rm" {
		return nil, errNoTurn
	}
	var queryOwner *zoneTurn
	var choice *pcInventory
	if q.PC != nil || q.Op == "assistant-pc" {
		id := q.ID
		var err error
		q, err = z.assistantPC(q)
		if err != nil {
			return nil, err
		}
		if ctx.Err() != nil {
			return nil, errNoTurn
		}
		switch q.Op {
		case "pc-tasks":
			return z.pcTasks(q)
		case "pc-exec":
			return z.pcExec(ctx, q)
		case "pc-script":
			return z.pcScript(ctx, q)
		case "wait", "cancel":
			if t := z.turns[id]; t != nil && t.scripts != nil {
				return z.pcScriptAction(ctx, t, q)
			}
		case "pc-port":
			return z.pcPort(ctx, q)
		case "pc-toolchain", "pc-tool-wait", "pc-exec-cancel":
			return z.pcToolchain(ctx, q)
		case "pc-sync":
			return z.pcSync(ctx, q)
		case "pc-vm-put", "pc-vm-get", "pc-vm-stop":
			return z.pcVM(ctx, q)
		case "pc-get":
			if q.Mode == "" && len(q.Params) == 2 && flatPCResult(q.Params[0]) {
				return z.pcVM(ctx, q)
			}
		case "pc-mv", "pc-rm":
			return z.pcManage(ctx, q)
		case "pc-put":
			return z.pcPut(ctx, q)
		case "pc-run":
			ctx, q, err = z.pcPreparedRun(ctx, q)
			if err != nil {
				return nil, errNoTurn
			}
		case "pc-ls", "pc-du":
			return z.pcFolder(ctx, q)
		case "pc-status", "pc-stations":
			return z.pcInspection(q)
		case "select":
			choice, err = z.pcInventory(q)
			if err != nil {
				return nil, err
			}
		case "jobs":
			queryOwner = z.turns[id]
			if queryOwner == nil {
				return nil, errNoTurn
			}
		}
		if (q.Op == "wait" || q.Op == "cancel") && q.Slot != 0 {
			ctx = context.WithValue(ctx, pcFirstHop{}, q.Slot)
			q.Slot = 0
		}
	}
	if z.cli != nil && (ctx.Err() != nil || !cliEvent(q)) {
		return nil, errNoTurn
	}
	// This authenticated read does not consume a receipt or advance history.
	// A direct jobs request cannot supply the owner through JSON.
	if queryOwner != nil {
		return z.jobsFor(ctx, q, queryOwner)
	}
	// Reopening a persistent host starts a new panel process. Attach the
	// boundary to its first committed operation; reads consume no history.
	if z.pairs.restored && z.store != nil {
		z.pairs.restored = false
		if z.hasPairTimers() {
			z.restartPairing()
			z.pairs.recordRestart = true
		}
	}
	// Previously an attachment snapshot and a copied string could occupy
	// the same bubble. Reject ambiguous new inputs before writing a marker,
	// while restoreZones still replays old receipts through step.
	if q.ambiguousSnapshot() {
		return nil, errors.New("附件和复制的文字需分别提供，请将说明作为下一条消息")
	}
	if q.Op == "checkpoint" && z.history != nil {
		if (z.tracksStationJobs() || z.hasStaleStage()) && !z.roomForRecovery("") {
			return nil, errHistoryCapacity
		}
		return z.history.checkpoint()
	}
	if len(q.Snapshot) > 0 {
		return nil, errRestore
	}
	if z.store != nil && sensitiveEvent(q) {
		return nil, errHistorySensitive
	}
	q, gatewayPoll := z.prepareStationPoll(q)
	readOnly := readOnlyZoneEvent(q) || stationStatusRead(q)
	resultEvent := q.Op == "pc-image-batch" || q.Op == "pc-get" || q.Op == "wait" || (q.Op == "act" || q.Op == "compute") && q.Task != ""
	if z.history != nil && !readOnly && (z.store != nil || resultEvent || q.Mode == "background" || z.tracksStationJobs()) {
		budget, ok := z.eventBudget(q)
		if !ok {
			return nil, errHistoryCapacity
		}
		if resultEvent {
			ctx = context.WithValue(ctx, stationResultBudget{}, budget)
		}
	}
	z.usedDispatchDetail = false
	z.usedEcho = false
	z.usedSlotList = false
	z.usedReturnedNames = false
	z.missingChannel.used = false
	z.usedMentionNotice = false
	z.usedPausedOutputs = false
	z.usedRecoveryFailure = false
	z.modeRead, z.modeUsed = nil, false
	defer func() { z.modeRead, z.modeUsed = nil, false }()
	oldMode := ""
	if z.hasModeTree() && z.wechat != nil && !readOnly {
		oldMode = z.wechat.Mode()
	}
	result, err := z.step(ctx, q)
	if z.hasModeTree() && !readOnly {
		if err == nil && !failedWithoutChanges(q, result) {
			if e := z.finishModeFile(q, oldMode); e != nil {
				z.fenced = true
				return nil, e
			}
		} else if z.modeUsed {
			// Do not let an uncommitted poll leak into the next event.
			z.fenced = true
			return nil, errRestore
		}
	}
	if gatewayPoll && err == nil && result["ok"] == true {
		z.refreshPolledTransfers(q)
	}
	if z.workerFault {
		z.workerFault = false
		if z.history != nil {
			z.history.full = true
			z.fenced = z.store != nil
		}
		return nil, errWorker
	}
	if z.archiveFault && z.history != nil {
		// A later replay could write successfully and produce a different
		// receipt. Preserve the previous durable snapshot instead.
		z.fenced = z.store != nil
		z.history.full = true
		return nil, errors.New("通信区存档写入失败，未覆盖上一次保存的记录")
	}
	if z.history != nil && err == nil && !failedWithoutChanges(q, result) && !readOnly {
		// An unobserved watch tick advances only the synthetic clock.
		// Do not retain screen, clipboard, or collection data it never used.
		if q.Op == "bridge-tick" && result["observed"] == false {
			q.Tick = &bridgeTickInput{ElapsedMS: q.Tick.ElapsedMS}
		}
		rec := zoneRecord{Dispatch: true, GatewayPoll: gatewayPoll, DispatchDetail: z.usedDispatchDetail, AllSlots: z.usedSlotList, ReturnedNames: z.usedReturnedNames, ListNames: listFrame(q),
			PausedOutputs:   z.usedPausedOutputs,
			RecoveryFailure: z.usedRecoveryFailure,
			UnicodeEcho:     z.usedEcho, MissingChannel: z.missingChannel.used, MentionNotice: z.usedMentionNotice, MentionUpgrade: z.recordMentionUpgrade, Revision: zoneRevision, PairRestart: z.pairs.recordRestart, Request: q, Outcome: z.outcome, Mode: z.modeRead}
		rec.Result = rec.resultHash(result)
		z.history.append(rec)
		z.recordMentionUpgrade = false
		z.pairs.recordRestart = false
	}
	z.outcome = nil
	if err == nil && stationStatusRead(q) {
		if report, ok := result["data"].(workspace.ComputeStatus); ok {
			result["data"] = z.liveTransfers(report)
		}
	}
	// Keep the durable select event identical to an operator selection.
	// Only the caller needs the human-facing text with the previous slot.
	if choice != nil && err == nil {
		return pcReply("selected", z.work, q.Slot, 0, choice.useText(q.Slot)), nil
	}
	return result, err
}

// Old replies never included forwarder observations. Reject attempts to
// label one of the new inputs as an event with the former semantics.
func observedOrcaRequest(q zoneInput) bool {
	if q.Op != "admin" || q.Admin == nil || len(q.Admin.Argv) == 0 || len(q.Admin.Payload) == 0 {
		return false
	}
	switch q.Admin.Argv[0] {
	case "orcalink":
		return true
	case "start", "stop", "set-port":
		var v map[string]json.RawMessage
		if json.Unmarshal(q.Admin.Payload, &v) != nil {
			return true
		}
		return v["forwarderFault"] != nil || v["observeLinks"] != nil || v["linkInventory"] != nil
	}
	return false
}
