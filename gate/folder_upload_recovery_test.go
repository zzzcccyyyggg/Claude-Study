package gate

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmagent"
)

func openUploadTestFolder(t *testing.T, root string) (*vmagent.FolderService, func()) {
	t.Helper()
	disk, err := vmagent.OpenDiskProjects(root)
	if err != nil {
		t.Fatal(err)
	}
	area, err := vmagent.OpenFileArea(disk, 64<<20)
	if err != nil {
		disk.Close()
		t.Fatal(err)
	}
	guest, err := vmagent.OpenFolderService(area)
	if err != nil {
		area.Close()
		disk.Close()
		t.Fatal(err)
	}
	return guest, func() {
		guest.Close()
		area.Close()
		disk.Close()
	}
}

// Each attempt opens a new control session and file service on the same
// temporary root. Only the ordinary put and data-lane messages cross the PC
// boundary. The test can drop a reply after the real file service handled it.
func TestFolderAccountingUploadRecovery(t *testing.T) {
	root := t.TempDir()
	const path = "素材/断点记录.bin"
	const tail = station.FileFrame + 37
	data := append(bytes.Repeat([]byte("A"), station.ChunkSize), bytes.Repeat([]byte("B"), tail)...)
	q := proto.PutReq{Path: path, Size: int64(len(data)), Sha256: fmt.Sprintf("%x", sha256.Sum256(data))}
	stem := filepath.Join(root, ".pc", "offline-parts", fmt.Sprintf("%x", sha256.Sum256([]byte(path))))
	target := filepath.Join(root, vmagent.DesktopDir, path)

	const (
		truncated    = "truncated"
		disconnected = "station-disconnected"
		lostBlock    = "lost-block-ack"
		lostCommit   = "lost-commit-ack"
		same         = "already-published"
	)
	first, both := [][2]int{{0, 0}}, [][2]int{{0, 1}}
	attempt := func(stage string, have, saved [][2]int, staged int) {
		t.Helper()
		guest, closeFolder := openUploadTestFolder(t, root)
		defer closeFolder()
		area := guest.FileArea
		c, peer := testControlPeer(t)
		defer peer.Close()
		pc, _ := controlConn(t, c)
		defer pc.Close()
		peer.SetDeadline(time.Now().Add(30 * time.Second))
		pc.SetDeadline(time.Now().Add(30 * time.Second))

		respond := func(m proto.Msg, lose net.Conn) {
			t.Helper()
			answer, err := guest.Handle(t.Context(), m)
			if err != nil || answer.T != "reply" || answer.ID != m.ID {
				t.Fatal(stage, m.T, answer.T, err)
			}
			if lose != nil {
				_ = lose.Close()
			}
			if err := proto.WriteMsg(peer, answer); err != nil {
				t.Fatal(err)
			}
		}
		mustSend(t, pc, "put", 74, q)
		request := mustRead(t, peer)
		if request.T != "put" {
			t.Fatal(request.T)
		}
		respond(request, nil)
		reg := mustRead(t, pc)
		var grant proto.PutReply
		if reg.T != "reply" || reg.ID != 74 || reg.Decode(&grant) != nil || grant.Done || !slices.Equal(grant.Have, have) || grant.Same != (stage == same) {
			t.Fatal(stage, reg.T, grant)
		}
		if stage == same {
			if grant.Xfer != "" || grant.Conns != 0 || area.AddedBytes() != q.Size || c.replay.LocalStatus().LastXfer != nil {
				t.Fatal("unexpected retransfer or double accounting", grant, area.AddedBytes())
			}
			t.Logf("%s same=true data lanes=0 published=%d", stage, area.AddedBytes())
			return
		}
		if grant.Xfer == "" || grant.Chunk != station.ChunkSize || grant.Conns < 1 || !slices.Contains(grant.Z, "zlib") {
			t.Fatal(stage, grant)
		}
		lane, done := openAccountLane(t, c, grant.Xfer, 0)
		defer lane.Close()
		lane.SetDeadline(time.Now().Add(30 * time.Second))
		var wire int64
		written := 0
		readSlice := func(op string) (proto.Msg, station.FileSlice) {
			t.Helper()
			m := mustRead(t, peer)
			var part station.FileSlice
			if m.T != "fixture.folder" || m.Decode(&part) != nil || part.Xfer != grant.Xfer || part.Op != op {
				t.Fatal(stage, m.T, part.Op)
			}
			return m, part
		}
		block := func(i int, compressed bool) {
			t.Helper()
			raw := data[i*station.ChunkSize:][:station.FolderChunk(q.Size, i)]
			body := raw
			h := proto.ChunkHdr{I: i, Sha256: fmt.Sprintf("%x", sha256.Sum256(raw))}
			if compressed {
				body = compressChunk(raw)
				if len(body) == 0 {
					t.Fatal("uncompressed fixture")
				}
				h.Z, h.N = "zlib", len(body)
			}
			if stage == truncated {
				wire += sendAccountFrame(t, lane, "chunk", h, body[:11])
				lane.Close()
				return
			}
			wire += sendAccountFrame(t, lane, "chunk", h, body)
			for offset := 0; offset < len(raw); {
				m, part := readSlice("write")
				end := min(len(raw), offset+station.FileFrame)
				if part.Index != i || part.Offset != int64(offset) || !bytes.Equal(part.Data, raw[offset:end]) {
					t.Fatal("wrong bytes delivered", i, offset)
				}
				if stage == disconnected && i == 1 && offset == station.FileFrame {
					// The decoder has all wire bytes. The last 37 logical bytes
					// do not reach the file service.
					peer.Close()
					readAccountFrame(t, lane, "error")
					return
				}
				lose := stage == lostBlock && end == len(raw)
				if lose {
					respond(m, lane)
				} else {
					respond(m, nil)
				}
				written += len(part.Data)
				if lose {
					return
				}
				offset = end
			}
			ack, _ := readAccountFrame(t, lane, "ok")
			var got struct {
				I *int `json:"i"`
			}
			if ack.Decode(&got) != nil || got.I == nil || *got.I != i {
				t.Fatal("missing block acknowledgement", i)
			}
		}
		switch stage {
		case truncated:
			block(0, true)
		case disconnected:
			block(0, true)
			block(1, false)
		case lostBlock:
			block(1, true)
		case lostCommit:
			wire += sendAccountFrame(t, lane, "commit", struct{}{}, nil)
			commit, _ := readSlice("commit")
			respond(commit, lane)
		}
		if stage != disconnected {
			release, _ := readSlice("release")
			respond(release, nil)
		}
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("upload still active", stage)
		}
		c.replay.peer.mu.Lock()
		stat := c.replay.peer.lastXfer
		c.replay.peer.mu.Unlock()
		if stat == nil || stat.Kind != "put" || stat.Bytes != wire {
			t.Fatal(stage, "wrong wire count", stat, wire)
		}
		mustSend(t, pc, "status", 75, struct{}{})
		status := mustRead(t, pc)
		var public proto.PcStatus
		if status.T != "reply" || status.ID != 75 || status.Decode(&public) != nil {
			t.Fatal("missing PC status")
		}
		if stage == disconnected {
			if public.Online || public.LastXfer != nil {
				t.Fatal("offline station still visible")
			}
		} else if !public.Online || public.LastXfer == nil || *public.LastXfer != *stat {
			t.Fatal("different public status", public.LastXfer, stat)
		}
		if stage == lostCommit {
			result, err := os.ReadFile(target)
			if err != nil || !bytes.Equal(result, data) || area.AddedBytes() != q.Size || written != 0 {
				t.Fatal("published file differs", err, len(result), area.AddedBytes(), written)
			}
			for _, ext := range []string{".json", ".part"} {
				if _, err := os.Stat(stem + ext); !os.IsNotExist(err) {
					t.Fatal("staging not consumed", ext, err)
				}
			}
		} else {
			if _, err := os.Stat(target); !os.IsNotExist(err) || area.AddedBytes() != 0 {
				t.Fatal("published early", err, area.AddedBytes())
			}
			part, err := os.ReadFile(stem + ".part")
			if err != nil || !bytes.Equal(part, data[:staged]) {
				t.Fatal("unexpected staged data", err, len(part), staged)
			}
			meta, err := os.ReadFile(stem + ".json")
			var record station.PutRecord
			if err != nil || json.Unmarshal(meta, &record) != nil || !slices.Equal(record.Done, saved) || record.Sha256 != q.Sha256 {
				t.Fatal("wrong persistent progress", err, record.Done, saved)
			}
			wantWritten := staged
			if stage == lostBlock {
				wantWritten = tail
			}
			if written != wantWritten {
				t.Fatal("wrong logical writes", written, wantWritten)
			}
		}
		t.Logf("%s wire=%d logical writes=%d staged=%d have=%v saved=%v published=%d", stage, wire, written, staged, grant.Have, saved, area.AddedBytes())
	}
	attempt(truncated, nil, nil, 0)
	attempt(disconnected, nil, first, station.ChunkSize+station.FileFrame)
	attempt(lostBlock, first, both, len(data))
	attempt(lostCommit, both, nil, 0)
	attempt(same, nil, nil, 0)
}

// Sending and acknowledging every block need not result in publication.
// Both attempts deliver identical bytes. Only the whole-file digest differs.
func TestFolderAccountingUploadReceipt(t *testing.T) {
	for _, valid := range []bool{true, false} {
		t.Run(fmt.Sprintf("matching-digest-%t", valid), func(t *testing.T) {
			root := t.TempDir()
			guest, closeFolder := openUploadTestFolder(t, root)
			defer closeFolder()
			c, peer := testControlPeer(t)
			pc, _ := controlConn(t, c)
			data := bytes.Repeat([]byte("r"), station.InlineBytes+1)
			sum := fmt.Sprintf("%x", sha256.Sum256(data))
			q := proto.PutReq{Path: "素材/回执.bin", Size: int64(len(data)), Sha256: sum}
			if !valid {
				q.Sha256 = fmt.Sprintf("%x", sha256.Sum256([]byte("other")))
			}
			reply := func(op string) proto.Msg {
				t.Helper()
				m := mustRead(t, peer)
				if op == "put" {
					if m.T != "put" {
						t.Fatal(m.T)
					}
				} else {
					var part station.FileSlice
					if m.T != "fixture.folder" || m.Decode(&part) != nil || part.Op != op {
						t.Fatal("missing operation", op, m.T, part.Op)
					}
				}
				ans, err := guest.Handle(t.Context(), m)
				if err != nil || ans.ID != m.ID {
					t.Fatal(err, ans.ID, m.ID)
				}
				if err := proto.WriteMsg(peer, ans); err != nil {
					t.Fatal(err)
				}
				return ans
			}
			mustSend(t, pc, "put", 12, q)
			reply("put")
			reg := mustRead(t, pc)
			var grant proto.PutReply
			if reg.T != "reply" || reg.ID != 12 || reg.Decode(&grant) != nil || grant.Xfer == "" {
				t.Fatal("bad registration")
			}
			lane, done := openAccountLane(t, c, grant.Xfer, 0)
			n := sendAccountFrame(t, lane, "chunk", proto.ChunkHdr{I: 0, Sha256: sum}, data)
			reply("write")
			readAccountFrame(t, lane, "ok")
			n += sendAccountFrame(t, lane, "commit", struct{}{}, nil)
			final := reply("commit")
			path := filepath.Join(root, vmagent.DesktopDir, q.Path)
			if valid {
				readAccountFrame(t, lane, "ok")
				got, err := os.ReadFile(path)
				if final.T != "reply" || err != nil || !bytes.Equal(got, data) || guest.AddedBytes() != q.Size {
					t.Fatal("missing confirmed file", final.T, err, guest.AddedBytes())
				}
			} else {
				bad, _ := readAccountFrame(t, lane, "error")
				var stationErr, pcErr proto.ErrorBody
				if final.T != "error" || final.Decode(&stationErr) != nil || stationErr.Code != "checksum" || bad.Decode(&pcErr) != nil || pcErr.Code != "xfer" || pcErr.Msg == "" || pcErr.Msg != stationErr.Msg {
					t.Fatal("lost checksum failure", stationErr, pcErr)
				}
				if _, err := os.Stat(path); !os.IsNotExist(err) || guest.AddedBytes() != 0 {
					t.Fatal("published bad file", err, guest.AddedBytes())
				}
			}
			reply("release")
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("lane not closed")
			}
			expectAccountStat(t, c.replay, "put", n)
		})
	}
}
