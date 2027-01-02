package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"wscompute/station"
	"wscompute/wxbridge"
)

const (
	nativeRoot       = ".wxbridge/"
	nativeControl    = "control/contacts.json"
	nativeInput      = "data/transfer/in/"
	nativeOutputRoot = "data/transfer/out/"
	nativeStageRoot  = nativeRoot + "xfer/out/"
)

var errNative = errors.New("通信区目录不完整、包含不支持的状态或不符合本地存储要求")

// These files are carried in the initial history, independently of event
// records. Restarts never reopen the source directory.
type bridgeSeed struct {
	// Old seeds did not queue notices for unsigned group markers. Preserve
	// their original replay even after the first post-upgrade operation.
	GroupNotices bool                `json:"group_notices,omitempty"`
	ImportID     string              `json:"import_id,omitempty"`
	Files        wxbridge.BridgeTree `json:"files"`
}

func validImportID(id string) bool {
	if len(id) != 32 {
		return false
	}
	b, err := hex.DecodeString(id)
	return err == nil && hex.EncodeToString(b) == id
}

// Persist an identity only in the local history. Two fresh stores loaded
// from identical native files must not share terminal observations.
func freshImportID() string {
	var id [16]byte
	rand.Read(id[:])
	return hex.EncodeToString(id[:])
}

type bridgeConfig struct {
	nativeTargetSettings
	Contact string `json:"contact,omitempty"`
	Quote   string `json:"quote,omitempty"`
	OutAuto *bool  `json:"outAuto,omitempty"`
}

func nativeJSON(v any) []byte {
	raw, e := json.Marshal(v)
	if e != nil {
		return nil
	}
	return raw
}

func peerPath(p wxbridge.PeerSlot, name string) string { return path.Join(nativeRoot, p.Dir, name) }
func peerHeader(p wxbridge.PeerSlot) string {
	if p.Group {
		return p.Name + "(1)"
	}
	return p.Name
}

// Do not let a duplicate key silently replace a destination or a state.
func nativeUnique(d *json.Decoder, depth int, exactKeys bool) bool {
	if depth > 32 {
		return false
	}
	t, e := d.Token()
	if e != nil {
		return false
	}
	delim, ok := t.(json.Delim)
	if !ok {
		return true
	}
	if delim != '{' && delim != '[' {
		return false
	}
	keys := map[string]bool{}
	for d.More() {
		childMap := false
		if delim == '{' {
			k, e := d.Token()
			field, ok := k.(string)
			if !exactKeys {
				// encoding/json also accepts case variants of tagged fields.
				field = strings.ToUpper(field)
				childMap = depth == 0 && (field == "SLOTS" || field == "TASKS" || field == "FINALS" || field == "SHA256" || field == "STAGES")
			}
			if e != nil || !ok || keys[field] {
				return false
			}
			keys[field] = true
		}
		if !nativeUnique(d, depth+1, childMap) {
			return false
		}
	}
	_, e = d.Token()
	return e == nil
}

func validateNative(tree wxbridge.BridgeTree) error {
	if len(tree) == 0 || len(tree) > 200 || len(tree[nativeControl]) == 0 || len(tree[nativeControl]) > 16384 {
		return errNative
	}
	if wxbridge.CheckBridgeTransferBytes(tree) != nil {
		return errHistoryCapacity
	}
	for key, v := range tree {
		if len(key) > 512 {
			return errHistoryCapacity
		}
		if wxbridge.IsReplyArchive(key) {
			if len(v) == 0 || len(v) > 512<<10 || !utf8.Valid(v) || bytes.IndexByte(v, 0) >= 0 || restrictedContent(v) {
				return errHistorySensitive
			}
			continue
		}
		if strings.HasPrefix(key, nativeInput) {
			name := strings.TrimPrefix(key, nativeInput)
			if !station.ValidSharedName(name) || !wxbridge.VisibleOutputName(name) || restrictedAttachment(name, v) || wxbridge.CheckInbound(time.Time{}, 0, wxbridge.Attachment{Name: name, Data: v}).Reason != "" {
				return errNative
			}
			continue
		}
		if strings.HasPrefix(key, nativeStageRoot) || strings.HasPrefix(key, nativeOutputRoot) {
			name := path.Base(key)
			if !station.ValidSharedName(name) || !wxbridge.VisibleOutputName(name) || restrictedWorkspaceOutput(name, v) {
				return errNative
			}
			continue
		}
		if key == nativeRoot+"pause" && len(v) == 0 {
			continue
		}
		if !strings.HasSuffix(key, ".json") || !validBridgeJSONSize(key, v) || !utf8.Valid(v) || !json.Valid(v) || !nativeUnique(json.NewDecoder(bytes.NewReader(v)), 0, false) {
			return errNative
		}
		if restrictedJSON(v) {
			return errHistorySensitive
		}
	}
	return nil
}

func (z *zoneSession) nativeSnapshot() (wxbridge.BridgeTree, error) {
	return z.nativeRouteSnapshot(false)
}

func (z *zoneSession) nativeRouteSnapshot(host bool) (wxbridge.BridgeTree, error) {
	return z.routeSnapshot(host, true, false)
}

func (z *zoneSession) routeSnapshot(host, includeFiles, backup bool) (wxbridge.BridgeTree, error) {
	return z.routeSnapshotWithTurns(host, includeFiles, backup, includeFiles, true)
}

func (z *zoneSession) routeSnapshotWithTurns(host, includeFiles, backup, includeTurns, includeTargets bool) (wxbridge.BridgeTree, error) {
	// Only a transcript can restore the old spelling of an installed
	// group. A bare native tree would assign a different member on load.
	if !backup && z.needsGroupUpgrade() {
		return nil, errNative
	}
	// A failed probe cannot be materialized as a healthy connection.
	if x := z.loop.connection; x != nil && (!x.active.Ready || !includeTargets && x.customTargets) {
		return nil, errNative
	}
	if z.wechat == nil || !host && z.manager.Authorize(z.comm, z.work) != nil || z.yield.Blocked() || z.roster == "" {
		return nil, errNative
	}
	b := z.wechat
	mode := b.SavedMode()
	cfg := bridgeConfig{Contact: b.PrimaryContact(), Quote: "drop"}
	if mode.Inline {
		cfg.Quote = "inline"
	}
	auto := z.outbound.Automatic()
	cfg.OutAuto = &auto
	if x := z.loop.connection; includeTargets && x != nil {
		cfg.nativeTargetSettings = x.applied
		if !backup {
			cfg.nativeTargetSettings = x.portableTargets()
		}
		if cfg.configured() && len(nativeJSON(cfg)) > 16<<10 {
			return nil, errNative
		}
	}
	slots := b.ExportSlots()
	tree := wxbridge.BridgeTree{
		nativeControl:                   []byte(z.roster),
		nativeRoot + "peers.json":       slots.Peers,
		nativeRoot + "group-slots.json": slots.Groups,
		nativeRoot + "config.json":      nativeJSON(cfg),
		nativeRoot + "status.json":      nativeJSON(z.bridgeStatusFile()),
	}
	if mode.Manual {
		tree[nativeRoot+"pause"] = []byte{}
	}
	if mode.HaveSequence {
		tree[nativeRoot+"modeseq.json"] = nativeJSON(row{"seq": mode.Sequence})
	}
	if cal := z.activeCalibration(); cal != nil {
		tree[nativeRoot+"layout.json"] = nativeJSON(cal)
	}
	meta := newNativeIndex(z.now)
	for _, p := range b.PeerSlots() {
		route, ok := b.SavedRoute(p.Name, p.Group)
		if !ok {
			return nil, errNative
		}
		tree[peerPath(p, "route.json")] = nativeJSON(route)
		seen, ok := b.ExportSeen(peerHeader(p), p.Group)
		if !ok {
			return nil, errNative
		}
		if !bytes.Equal(seen, []byte("null")) {
			tree[peerPath(p, "bubbles.json")] = seen
		}
		pending, ok := b.ExportPending(p.Name, p.Group, z.now)
		if !ok {
			return nil, errNative
		}
		tree[peerPath(p, "pending.json")] = pending
		batch, ok := b.ExportBatch(p.Name, p.Group)
		if !ok {
			return nil, errNative
		}
		tree[peerPath(p, "batch.json")] = batch
		files, ok := b.ExportBatchFiles(p.Name, p.Group)
		if !ok {
			return nil, errNative
		}
		for _, f := range files {
			if z.inbox == nil || z.manager.AuthorizeFiles(z.comm, z.work) != nil {
				return nil, errNative
			}
			raw, err := z.inbox.Input(f.Name)
			if err != nil || !bytes.Equal(raw, f.Data) {
				return nil, errNative
			}
			if !backup && includeFiles && z.saveReceipt(meta, p.Slot, f.Name, raw, true) != nil {
				return nil, errNative
			}
			tree[nativeInput+f.Name] = raw
		}
	}
	if !backup {
		if e := z.exportReplyArchives(tree, meta); e != nil {
			return nil, e
		}
	}
	if e := z.exportNativeQueues(tree, meta, includeFiles, backup, includeTargets); e != nil {
		return nil, e
	}
	if includeTurns {
		if e := z.exportNativeTurns(tree); e != nil {
			return nil, e
		}
	}
	if includeFiles {
		if e := z.storeNativeFiles(tree, meta, !backup); e != nil {
			return nil, e
		}
	}
	if e := z.sealPartialRows(tree, meta); e != nil {
		return nil, e
	}
	meta.seal(tree)
	return tree, validateNative(tree)
}

func (z *zoneSession) loadBridgeSeed(seed *bridgeSeed) error {
	return z.loadNativeRoute(seed, false, zoneRevision)
}

func (z *zoneSession) loadNativeRoute(seed *bridgeSeed, host bool, revision uint8) error {
	tree := seed.Files
	if e := validateNative(tree); e != nil {
		return e
	}
	meta, e := readNativeIndex(tree)
	if e != nil || !meta.At.IsZero() && !z.now.Equal(meta.At) {
		return errNative
	}
	if seed.GroupNotices && (revision < 44 || seed.ImportID == "" || meta.Version != 0 || len(tree[nativeControl]) == 0 || !rawGroupMarkers(tree)) {
		return errNative
	}
	// The host's control directory may expose only an enabled subset of
	// the roster already restored from state.json.
	if !host {
		if _, e := z.replaceRoster(tree[nativeControl]); e != nil {
			return errNative
		}
	}
	b, e := z.controlReader().NewWithSlots([]byte(z.roster), wxbridge.PeerSlotFiles{Peers: tree[nativeRoot+"peers.json"], Groups: tree[nativeRoot+"group-slots.json"]})
	if e != nil {
		return errNative
	}
	// A cold import can renumber the queue and reuse a saved terminal
	// handle. Scope observations to this input tree, including on replay.
	z.collectSource = digestFile(nativeJSON(tree))
	// Older histories have no import ID. Keep their exact observation
	// format so already recorded collections can still replay.
	if seed.ImportID != "" {
		if !validImportID(seed.ImportID) {
			return errNative
		}
		z.collectSource = digestFile(nativeJSON([]string{z.collectSource, seed.ImportID}))
	}
	z.wechat = b
	z.literalNames = z.legacyV34
	var cfg bridgeConfig
	if data, ok := tree[nativeRoot+"config.json"]; ok && station.DecodeStrict(data, &cfg) != nil {
		return errNative
	}
	z.outbound = wxbridge.NewOutbound(cfg.OutAuto == nil || *cfg.OutAuto)
	_, manual := tree[nativeRoot+"pause"]
	mode := wxbridge.SavedMode{Manual: manual, Inline: cfg.Quote == "inline"}
	if data, ok := tree[nativeRoot+"modeseq.json"]; ok {
		var saved struct {
			Seq *uint64 `json:"seq"`
		}
		if station.DecodeStrict(data, &saved) != nil || saved.Seq == nil {
			return errNative
		}
		mode.HaveSequence = true
		mode.Sequence = *saved.Seq
	}
	b.RestoreMode(mode)
	if data, ok := tree[nativeRoot+"config.json"]; ok {
		if err := z.restoreNativeConfig(data, cfg); err != nil {
			return err
		}
	}
	b.SetReady(z.ingressReady())
	z.bindIntake()
	if data, ok := tree[nativeRoot+"layout.json"]; ok {
		var saved wxbridge.Calibration
		if station.DecodeStrict(data, &saved) != nil || !saved.Valid() {
			return errNative
		}
		z.calibration = &saved
	}
	// Only the current roster chooses paths and destinations.
	live := map[string]bool{}
	staged := map[string]string{}
	peers := b.PeerSlots()
	if !checkGroupNoticeSlots(meta, tree, peers, revision) || !checkRecoveryHintSlots(meta, tree, peers, revision) {
		return errNative
	}
	for _, p := range peers {
		live[peerPath(p, ".")] = true
		if data, ok := tree[peerPath(p, "route.json")]; ok {
			var route wxbridge.SavedRoute
			if station.DecodeStrict(data, &route) != nil || !b.RestoreRoute(p.Name, p.Group, route) {
				return errNative
			}
		}
		if data, ok := tree[peerPath(p, "bubbles.json")]; ok {
			if wxbridge.DecodeSeen(data) == nil || !b.LoadSeen(peerHeader(p), p.Group, data) {
				return errNative
			}
		}
	}
	for _, p := range peers {
		if data, ok := tree[peerPath(p, "pending.json")]; ok && !b.LoadPending(p.Name, p.Group, z.now, data) {
			return errNative
		}
		if data, ok := tree[peerPath(p, "batch.json")]; ok {
			names, valid := wxbridge.BatchNames(data)
			if !valid {
				return errNative
			}
			attachments, e := z.restoreNativeInputs(tree, meta, staged, p, names, true)
			if e != nil {
				return e
			}
			if !b.LoadBatchAt(p.Name, p.Group, data, attachments, z.now) {
				return errNative
			}
		}
	}
	user := ""
	if host {
		comm, ok := z.manager.Get(z.comm)
		if !ok {
			return errNative
		}
		user = comm.User
	}
	if wxbridge.ValidateRecordedStages(tree, user, z.legacyFiles) != nil {
		return errNative
	}
	if e = z.loadNativeQueues(tree, peers, meta, staged, user); e != nil {
		return e
	}
	if meta.Version == 2 && len(staged) != len(meta.Receipts) {
		return errNative
	}
	if e = z.loadReplyArchives(tree, peers, meta); e != nil {
		return e
	}
	if e = z.loadNativeFiles(tree, peers, meta); e != nil {
		return e
	}
	for key := range tree {
		if strings.HasPrefix(key, nativeInput) && staged[strings.TrimPrefix(key, nativeInput)] == "" {
			return errNative
		}
		switch key {
		case nativeRoot + "pending.json", nativeRoot + "batch.json", nativeRoot + "bubbles.json", nativeRoot + "inflight.json", nativeRoot + "route.json", nativeRoot + "got.json", nativeRoot + "files.json", nativeRoot + "turns.json", nativeRoot + "agents.json":
			if !live[path.Dir(key)] {
				return errNative
			}
		}
		if strings.HasPrefix(key, nativeRoot+"peers/") {
			dir := path.Dir(key)
			if path.Base(dir) == "queue" || path.Base(dir) == "outbox" {
				dir = path.Dir(dir)
			}
			if !live[dir] {
				return errNative
			}
		}
	}

	for _, p := range peers {
		if data, ok := tree[peerPath(p, "inflight.json")]; ok {
			z.notifyIntake(b.RecoverInflightJSON(z.now, p.Name, "", p.Group, data))
		}
	}
	if seed.GroupNotices {
		z.queueGroupRestarts(tree, peers)
	}
	return nil
}

func separateTrees(src, dest string) error {
	a, e := filepath.Abs(src)
	if e != nil {
		return errNative
	}
	b, e := filepath.Abs(dest)
	if e != nil {
		return errNative
	}
	a, b = strings.ToLower(filepath.Clean(a))+string(os.PathSeparator), strings.ToLower(filepath.Clean(b))+string(os.PathSeparator)
	if strings.HasPrefix(a, b) || strings.HasPrefix(b, a) {
		return errNative
	}
	return nil
}

func transferBridge(ctx context.Context, op, src, dest string, w io.Writer) error {
	if err := separateTrees(src, dest); err != nil {
		return err
	}
	summary := row{"action": op}
	switch op {
	case "bridge-export":
		store, e := wxbridge.OpenTransferStore(src, false)
		if e != nil {
			return e
		}
		defer store.Close()
		z, e := loadStoredForExport(ctx, store)
		if e != nil {
			return e
		}
		defer z.close()
		tree, e := z.nativeSnapshot()
		if e != nil {
			return e
		}
		// Validate ownership and combined queue limits before creating a destination.
		check, e := newZones()
		if e != nil {
			return e
		}
		check.now = z.now
		e = check.loadBridgeSeed(&bridgeSeed{Files: tree})
		check.close()
		if e != nil {
			return e
		}
		if e = tree.WriteNew(dest); e != nil {
			return e
		}
		summary["files"], summary["comm"], summary["work"] = len(tree), z.comm, z.work
	case "bridge-import":
		tree, e := wxbridge.ReadBridgeTree(src)
		if e != nil {
			return e
		}
		z, e := newZones()
		if e != nil {
			return e
		}
		defer z.close()
		z.processes = ctx.Value(stationProcesses{}) == true
		meta, e := readNativeIndex(tree)
		if e != nil {
			return e
		}
		if !meta.At.IsZero() {
			z.now = meta.At.UTC()
		}
		seed := &bridgeSeed{Files: tree, ImportID: freshImportID(), GroupNotices: meta.Version == 0 && rawGroupMarkers(tree)}
		z.history = &zoneHistory{Version: 1, QueueClock: true, SeedRevision: zoneRevision, Epoch: z.now, Bridge: seed}
		if !z.history.chargeSeed() {
			return errHistoryCapacity
		}
		if e = z.loadBridgeSeed(seed); e != nil {
			return e
		}
		if !z.roomForRecovery("") || z.history.used > historyLimit-64*1024 {
			return errHistoryCapacity
		}
		store, e := wxbridge.OpenTransferStore(dest, true)
		if e != nil {
			return e
		}
		defer store.Close()
		if e = z.save(store, ""); e != nil {
			return e
		}
		summary["files"], summary["comm"], summary["work"] = len(tree), z.comm, z.work
	default:
		return errNative
	}
	return json.NewEncoder(w).Encode(summary)
}
