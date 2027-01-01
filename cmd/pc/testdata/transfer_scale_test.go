package main

// This file is mounted into cmd/pc by scripts/pc_transfer_scale.py using a
// build overlay. Abrupt exits terminate only the disposable test process.
import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"wscompute/proto"
	"wscompute/station"
)

const scaleName = "素材/scale.bin"
const guestName = "/home/dev/work/scale.bin"
const scaleResult = "成果/scale.bin"

func TestPCDiskTransferFixture(t *testing.T) {
	dir, err := os.Getwd()
	if err != nil || !strings.HasPrefix(filepath.Base(dir), "pc-transfer-") {
		t.Fatal("missing private working directory")
	}
	marker, err := os.ReadFile(".fixture")
	if err != nil || len(marker) != 32 || string(marker) != os.Getenv("PC_SCALE_FIXTURE") {
		t.Fatal("invalid fixture marker")
	}
	phase := os.Getenv("PC_SCALE_PHASE")
	if !slices.Contains([]string{"put-cut", "put-commit", "put-again", "vm-put", "vm-get", "get-cut", "get-sum", "get-again"}, phase) {
		t.Fatal("unknown phase")
	}
	info, err := os.Stat("source.bin")
	if err != nil {
		t.Fatal(err)
	}
	size := info.Size()
	blocks := station.FolderBlocks(size)
	if blocks < 6 || size > 8<<30 {
		t.Fatal("unexpected fixture size")
	}
	want := make([]bool, blocks)
	var prior [][2]int
	if json.Unmarshal([]byte(os.Getenv("PC_SCALE_DONE")), &prior) != nil || station.ExpandRanges(prior, want) != nil {
		t.Fatal("invalid previous bitmap")
	}
	seen := make([]bool, blocks)
	var mu sync.Mutex
	var commit, sum int
	var announced, duplicate bool
	// read/write indices are observed downstream of the real gate, after the
	// folder service has completed the request but before its reply is sent.
	check := func() {
		for i := range seen {
			if seen[i] == want[i] {
				fmt.Fprintf(os.Stderr, "block %d: previous=%t, transferred=%t\n", i, want[i], seen[i])
				os.Exit(91)
			}
		}
	}
	cut := func(code int) {
		n := 0
		for _, v := range seen {
			if v {
				n++
			}
		}
		fmt.Printf("cut=%s started=%d total=%d\n", phase, n, blocks)
		os.Exit(code)
	}
	remoteName, guestRoot := scaleName, ""
	if os.Getenv("PC_SCALE_GUEST") == "1" {
		remoteName = scaleResult
		if strings.HasPrefix(phase, "vm-") {
			guestRoot = filepath.Join(dir, "guest")
		}
	}
	c := newTransferPipeWithGuest(t, filepath.Join(dir, "station"), guestRoot, size*2+64<<20, func(req, resp proto.Msg) {
		if resp.T != "reply" {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch req.T {
		case "put":
			var r proto.PutReply
			if resp.Decode(&r) != nil {
				os.Exit(92)
			}
			announced = slices.Equal(r.Have, prior)
			duplicate = r.Same
		case "fixture.folder":
			var q struct {
				Op     string `json:"op"`
				Index  int    `json:"index"`
				Offset int64  `json:"offset"`
				SHA    string `json:"sha256"`
			}
			if req.Decode(&q) != nil {
				os.Exit(93)
			}
			switch q.Op {
			case "write", "read":
				if q.Index < 0 || q.Index >= blocks || want[q.Index] || (q.Offset == 0 && seen[q.Index]) || (q.Op == "write") != strings.HasPrefix(phase, "put") {
					os.Exit(94)
				}
				if q.Offset == 0 {
					seen[q.Index] = true
				}
				if phase == "put-cut" && q.SHA != "" {
					cut(86)
				}
				if phase == "get-cut" && q.Offset == 0 {
					var partial downloadRecord
					b, e := os.ReadFile("result.bin" + partialSuffix + ".json")
					if e == nil && json.Unmarshal(b, &partial) == nil && len(partial.Done) > 0 {
						cut(88)
					}
				}
			case "commit":
				commit++
				if phase == "put-commit" && announced && !duplicate && commit == 1 {
					check()
					cut(87)
				}
			case "sum":
				sum++
				if phase == "get-sum" && sum == 1 {
					check()
					cut(89)
				}
			}
		}
	})
	if strings.HasPrefix(phase, "vm-") {
		op := strings.TrimPrefix(phase, "vm-")
		args := []string{guestName}
		if op == "put" {
			args = []string{scaleName, guestName}
		}
		if size > station.ConfirmFileBytes && op == "put" {
			var remote *remoteError
			e := runVMFile(c, op, args, true)
			if !errors.As(e, &remote) || remote.Code != "confirm" {
				t.Fatalf("VM expected confirm, got %v", e)
			}
			fmt.Println("VM size confirmation enforced")
		}
		if e := runVMFile(c, op, append([]string{"--yes"}, args...), true); e != nil {
			t.Fatal(e)
		}
		return
	}
	if strings.HasPrefix(phase, "put") {
		err = runPut(c, []string{"source.bin", scaleName}, true)
	} else {
		if phase == "get-cut" && size > station.ConfirmFileBytes {
			var remote *remoteError
			e := runGet(c, []string{"-f", remoteName, "result.bin"}, true)
			if !errors.As(e, &remote) || remote.Code != "toolarge" {
				t.Fatalf("expected confirmation, got %v", e)
			}
			if _, e = os.Stat("result.bin" + partialSuffix); !os.IsNotExist(e) {
				t.Fatal("pre-confirmation download")
			}
			fmt.Println("default size limit enforced")
		}
		err = runGet(c, []string{"-yf", remoteName, "result.bin"}, true)
	}
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	switch phase {
	case "put-again":
		if !duplicate || commit != 0 || sum != 0 || slices.Contains(seen, true) {
			t.Fatal("lost commit response caused repeat upload")
		}
		fmt.Println("put-again same=true writes=0 commits=0")
	case "get-again":
		if !slices.Contains(want, true) || slices.Contains(want, false) || slices.Contains(seen, true) || sum != 1 || commit != 0 {
			t.Fatal("expected exactly one checksum and zero reads")
		}
		fmt.Println("get-again reads=0 sums=1")
	default:
		t.Fatalf("expected a forced interruption, announced=%t, phase=%s", announced, phase)
	}
}
