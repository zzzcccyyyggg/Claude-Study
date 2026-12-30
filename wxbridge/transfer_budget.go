package wxbridge

import (
	"io/fs"
	"strings"
)

const (
	// Offline bridge indexes may contain pending one-shot station results.
	// Their ordinary metadata is still limited to 512 KiB. Reserve at most
	// 512 KiB of raw payload in up to 64 separate base64 strings. The entire
	// encoded index still counts against the ordinary transfer budget.
	ClaimSourceLimit   = 512 << 10
	bridgeIndexLimit   = (512 << 10) + (ClaimSourceLimit+2)/3*4 + 4*64
	smallTransfer      = 256 << 10
	directoryAllowance = 25 << 20
	// NativeStageLimit is a total for the communication area's queued
	// attachments. Media checks can impose a lower limit on one file.
	NativeStageLimit = 20 << 20
	hostSessionBase  = (4 << 20) + 32
	// The same bytes may be embedded in the host's backup. Per-file
	// base64 padding may be slightly larger than encoding one stream.
	hostSessionExtra = ((directoryAllowance+NativeStageLimit+2)/3)*4 + 1024
)

// LargeOutputUsage identifies only flat workspace outputs and private
// send-queue copies. It accepts either a bridge-relative key or the exact
// corresponding host key. It does not clean paths or authorize delivery.
// Small files, intake, metadata and unrecognized keys keep the old budget.
func LargeOutputUsage(key string, n int) (directory, stage int) {
	if n <= smallTransfer || len(key) > 512 || !fs.ValidPath(key) {
		return 0, 0
	}
	if rest, ok := strings.CutPrefix(key, "home/"); ok {
		user, rel, found := strings.Cut(rest, "/")
		if !found || !stageUser(user) {
			return 0, 0
		}
		key = rel
	}
	if leaf, ok := strings.CutPrefix(key, "data/transfer/out/"); ok && nativeSafeName(leaf) {
		return n, 0
	}
	if rest, ok := strings.CutPrefix(key, nativeStagePrefix); ok {
		folder, leaf, found := strings.Cut(rest, "/")
		if found && stageFolder.MatchString(folder) && nativeSafeName(leaf) {
			return 0, n
		}
	}
	return 0, 0
}

// Keep the shared limits independent of traversal order, including when
// a host directory contains more than one paired communication area.
type transferBudget struct {
	layout                   treeLayout
	normal, directory, stage int
}

func (l treeLayout) budget() transferBudget {
	return transferBudget{l, l.total, directoryAllowance, NativeStageLimit}
}

func (b transferBudget) usage(key string, n int) (directory, stage int) {
	if (b.layout.marker == HostStateFile) != strings.HasPrefix(key, "home/") {
		return 0, 0
	}
	return LargeOutputUsage(key, n)
}

// A small file still needs ordinary room, even after the large-file
// allowance is exhausted. Check the actual class again after reading.
func (b transferBudget) readLimit(key string) int {
	ordinary := min(b.normal, b.layout.limit(key))
	if b.layout.marker == HostStateFile && key == HostHistoryFile && b.normal >= hostSessionBase {
		return hostSessionBase + hostSessionExtra
	}
	out, stage := b.usage(key, smallTransfer+1)
	if out > 0 {
		return max(min(ordinary, smallTransfer), b.directory)
	}
	if stage > 0 {
		return max(min(ordinary, smallTransfer), b.stage)
	}
	return ordinary
}
func (b *transferBudget) add(key string, n int) bool {
	out, stage := b.usage(key, n)
	switch {
	case out > 0:
		b.directory -= out
		return b.directory >= 0
	case stage > 0:
		b.stage -= stage
		return b.stage >= 0
	case b.layout.marker == HostStateFile && key == HostHistoryFile:
		if n > hostSessionBase+hostSessionExtra {
			return false
		}
		n = min(n, hostSessionBase)
	}
	if n > b.layout.limit(key) {
		return false
	}
	b.normal -= n
	return b.normal >= 0
}

// CheckBridgeTransferBytes applies the bridge accounting to in-memory
// projections before allocating a destination. Full layout, queue and
// recipient validation are separate.
func CheckBridgeTransferBytes(tree BridgeTree) error {
	budget := bridgeLayout.budget()
	for key, data := range tree {
		if !budget.add(key, len(data)) {
			return ErrStoreLimit
		}
	}
	return nil
}
