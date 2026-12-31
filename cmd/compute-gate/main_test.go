package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"wscompute/pcagent"
	"wscompute/proto"
)

func writePairFixture(t *testing.T, dir, pairID string) (string, pcagent.PairingMaterial) {
	t.Helper()
	material, err := pcagent.GeneratePairingMaterial(pairID, nil)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "pair.json")
	b, err := json.Marshal(struct {
		PairID      string `json:"pair_id"`
		PublicKey   string `json:"public_key"`
		Fingerprint string `json:"fingerprint"`
	}{pairID, material.PublicKey, material.Fingerprint})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	return path, material
}

func pairInput(t *testing.T, material pcagent.PairingMaterial) []byte {
	t.Helper()
	var in bytes.Buffer
	hello, err := proto.NewMsg("hello", 0, proto.Hello{Role: "station", Min: 1, Max: 1, Agent: "selftest/1"})
	if err != nil {
		t.Fatal(err)
	}
	pair, err := proto.NewMsg("pair", 1, proto.PairRequest{Pub: material.PublicKey})
	if err != nil {
		t.Fatal(err)
	}
	if err := proto.WriteMsg(&in, hello); err != nil {
		t.Fatal(err)
	}
	if err := proto.WriteMsg(&in, pair); err != nil {
		t.Fatal(err)
	}
	return in.Bytes()
}

func TestRunPairHandlesHelloAndOneShotReply(t *testing.T) {
	dir := t.TempDir()
	path, material := writePairFixture(t, dir, "0123456789abcdef")
	var out bytes.Buffer
	if err := runPair([]string{"compute-gate", "--pair", "0123456789abcdef", "--pair-record", path}, bytes.NewReader(pairInput(t, material)), &out); err != nil {
		t.Fatal(err)
	}
	gotHello, err := proto.ReadMsg(&out)
	if err != nil || gotHello.T != "hello" {
		t.Fatalf("hello=%+v err=%v", gotHello, err)
	}
	var hello proto.Hello
	if err := gotHello.Decode(&hello); err != nil || hello.Role != "gate" {
		t.Fatalf("hello body=%+v err=%v", hello, err)
	}
	gotReply, err := proto.ReadMsg(&out)
	if err != nil || gotReply.T != "reply" || gotReply.ID != 1 {
		t.Fatalf("reply=%+v err=%v", gotReply, err)
	}
	var reply proto.PairReply
	if err := gotReply.Decode(&reply); err != nil || reply.Fingerprint != material.Fingerprint {
		t.Fatalf("reply body=%+v err=%v", reply, err)
	}
	if _, err := proto.ReadMsg(&out); !errors.Is(err, io.EOF) {
		t.Fatalf("expected one-shot EOF, got %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("pair record was not consumed: %v", err)
	}
	if _, err := os.Stat(path + ".consuming"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("pair tombstone was not removed: %v", err)
	}
	if err := runPair([]string{"compute-gate", "--pair", "0123456789abcdef", "--pair-record", path}, bytes.NewReader(nil), io.Discard); err == nil {
		t.Fatal("consumed pair record was reusable")
	}
}

func TestRunPairRejectsRecordMismatchAndUnknownFields(t *testing.T) {
	dir := t.TempDir()
	path, material := writePairFixture(t, dir, "0123456789abcdef")
	if err := runPair([]string{"compute-gate", "--pair", "fedcba9876543210", "--pair-record", path}, bytes.NewReader(nil), io.Discard); err == nil {
		t.Fatal("pair id mismatch accepted")
	}
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, append(pairRecordJSON(material), []byte(`,"unexpected":true}`)...), 0600); err != nil {
		t.Fatal(err)
	}
	if err := runPair([]string{"compute-gate", "--pair", "0123456789abcdef", "--pair-record", bad}, bytes.NewReader(nil), io.Discard); err == nil {
		t.Fatal("unknown record field accepted")
	}
	dup := filepath.Join(dir, "duplicate.json")
	if err := os.WriteFile(dup, append(pairRecordJSON(material), []byte(`,"pair_id":"0123456789abcdef"}`)...), 0600); err != nil {
		t.Fatal(err)
	}
	if err := runPair([]string{"compute-gate", "--pair", "0123456789abcdef", "--pair-record", dup}, bytes.NewReader(nil), io.Discard); err == nil {
		t.Fatal("duplicate record field accepted")
	}
}

func TestPairRecordRejectsSymlinkedAncestor(t *testing.T) {
	root := t.TempDir()
	actual := filepath.Join(root, "actual")
	if err := os.Mkdir(actual, 0700); err != nil {
		t.Fatal(err)
	}
	path, material := writePairFixture(t, actual, "0123456789abcdef")
	link := filepath.Join(root, "linked")
	if err := os.Symlink(actual, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	redirected := filepath.Join(link, filepath.Base(path))
	if err := os.Rename(path, filepath.Join(actual, "redirected.json")); err != nil {
		t.Fatal(err)
	}
	// Recreate the record below the real directory so the test exercises the
	// ancestor walk rather than a missing leaf.
	data, err := json.Marshal(struct {
		PairID      string `json:"pair_id"`
		PublicKey   string `json:"public_key"`
		Fingerprint string `json:"fingerprint"`
	}{material.PairID, material.PublicKey, material.Fingerprint})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(actual, filepath.Base(path)), data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadPairStore(redirected, material.PairID); err == nil {
		t.Fatal("pair record through symlinked ancestor was accepted")
	}
}

func pairRecordJSON(material pcagent.PairingMaterial) []byte {
	b, _ := json.Marshal(struct {
		PairID      string `json:"pair_id"`
		PublicKey   string `json:"public_key"`
		Fingerprint string `json:"fingerprint"`
	}{"0123456789abcdef", material.PublicKey, material.Fingerprint})
	return bytes.TrimSuffix(b, []byte("}"))
}

func TestServePairHonorsCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := servePair(ctx, bytes.NewReader(nil), io.Discard, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v", err)
	}
}
