package gate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"wscompute/pcagent"
	"wscompute/proto"
)

func pairTestMaterial(t *testing.T) pcagent.PairingMaterial {
	t.Helper()
	m, err := pcagent.GeneratePairingMaterial("0123456789abcdef", bytes.NewReader(bytes.Repeat([]byte{0x52}, 128)))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func pairTestHandler(t *testing.T, expires time.Time) (*PairFrameHandler, *MemoryPairStore, pcagent.PairingMaterial) {
	t.Helper()
	m := pairTestMaterial(t)
	store, err := NewMemoryPairStore(PairRecord{PairID: m.PairID, PublicKey: m.PublicKey, Fingerprint: m.Fingerprint, ExpiresAt: expires})
	if err != nil {
		t.Fatal(err)
	}
	h, err := NewPairFrameHandler(m.PairID, store)
	if err != nil {
		t.Fatal(err)
	}
	return h, store, m
}

func pairHello(t *testing.T, h *PairFrameHandler) {
	t.Helper()
	m, err := proto.NewMsg("hello", 0, proto.Hello{Role: "station", Min: 1, Max: 1, Agent: "selftest/1"})
	if err != nil {
		t.Fatal(err)
	}
	r, err := h.Handle(context.Background(), m)
	if err != nil || r.T != "hello" {
		t.Fatalf("hello: %#v %v", r, err)
	}
	var out proto.Hello
	if r.Decode(&out) != nil || out.Role != "gate" || out.Min != 1 || out.Max != 1 {
		t.Fatalf("bad gate hello: %#v", out)
	}
}

func pairErrCode(t *testing.T, m proto.Msg) string {
	t.Helper()
	if m.T != "error" {
		t.Fatalf("expected error frame, got %#v", m)
	}
	var body proto.ErrorBody
	if m.Decode(&body) != nil {
		t.Fatal("invalid error body")
	}
	return body.Code
}

func TestPairFrameHandlerHelloPairAndOneShot(t *testing.T) {
	h, store, material := pairTestHandler(t, time.Now().Add(time.Hour))
	pairHello(t, h)
	req, _ := proto.NewMsg("pair", 1, proto.PairRequest{Pub: material.PublicKey})
	reqReply, err := h.Handle(context.Background(), req)
	if err != nil || reqReply.T != "reply" {
		t.Fatalf("pair: %#v %v", reqReply, err)
	}
	var receipt proto.PairReply
	if reqReply.Decode(&receipt) != nil || receipt.Fingerprint != material.Fingerprint {
		t.Fatalf("fingerprint mismatch: %#v", receipt)
	}
	again, _ := h.Handle(context.Background(), req)
	if got := pairErrCode(t, again); got != "pair_used" {
		t.Fatalf("repeat code %q", got)
	}
	store.mu.Lock()
	if !store.records[material.PairID].Consumed {
		t.Fatal("pair was not consumed")
	}
	store.mu.Unlock()
}

func TestNewPairFrameHandlerRejectsInvalidPairID(t *testing.T) {
	store, err := NewMemoryPairStore()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"", "0123456789ABCDEf", "0123456789abcde", "0123456789abcdef0", "../pair"} {
		if _, err := NewPairFrameHandler(id, store); !errors.Is(err, ErrPairInvalid) {
			t.Fatalf("pair id %q accepted: %v", id, err)
		}
	}
}

func TestPairFrameHandlerRejectsMalformedAndWrongSequence(t *testing.T) {
	h, _, material := pairTestHandler(t, time.Now().Add(time.Hour))
	bad, _ := proto.NewMsg("pair", 1, proto.PairRequest{Pub: material.PublicKey})
	if got := pairErrCode(t, mustPairHandle(t, h, bad)); got != "bad_sequence" {
		t.Fatalf("pair before hello code %q", got)
	}
	for _, body := range []string{
		`{"pub":"` + material.PublicKey + `","extra":1}`,
		`{"pub":"` + material.PublicKey + `","pub":"` + material.PublicKey + `"}`,
		`{"pub":"ssh-ed25519 not-base64"}`,
		`{"pub":"ssh-ed25519 ` + material.PublicKey[len("ssh-ed25519 "):] + ` trailing"}`,
	} {
		m := proto.Msg{T: "pair", ID: 2, Body: json.RawMessage(body)}
		if got := pairErrCode(t, mustPairHandle(t, h, m)); got != "bad_sequence" {
			// The sequence check is expected until hello is accepted. This keeps
			// malicious frames from reaching the injected store.
			t.Fatalf("malformed before hello code %q", got)
		}
	}
	pairHello(t, h)
	for _, body := range []string{
		`{"pub":"` + material.PublicKey + `","extra":1}`,
		`{"pub":"` + material.PublicKey + `","pub":"` + material.PublicKey + `"}`,
		`{"pub":"ssh-ed25519 not-base64"}`,
		`{"pub":"` + material.PublicKey[len("ssh-ed25519 "):] + ` trailing"}`,
	} {
		m := proto.Msg{T: "pair", ID: 2, Body: json.RawMessage(body)}
		if got := pairErrCode(t, mustPairHandle(t, h, m)); got != "bad_request" {
			t.Fatalf("malformed code %q", got)
		}
	}
}

func mustPairHandle(t *testing.T, h *PairFrameHandler, m proto.Msg) proto.Msg {
	t.Helper()
	r, err := h.Handle(context.Background(), m)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestPairFrameHandlerRejectsExpiredAndKeyMismatch(t *testing.T) {
	h, _, m := pairTestHandler(t, time.Unix(30, 0))
	h.Now = func() time.Time { return time.Unix(30, 0) }
	pairHello(t, h)
	req, _ := proto.NewMsg("pair", 1, proto.PairRequest{Pub: m.PublicKey})
	if got := pairErrCode(t, mustPairHandle(t, h, req)); got != "pair_expired" {
		t.Fatalf("expired code %q", got)
	}

	other, err := pcagent.GeneratePairingMaterial("0123456789abcdef", bytes.NewReader(bytes.Repeat([]byte{0x53}, 128)))
	if err != nil {
		t.Fatal(err)
	}
	h2, _, _ := pairTestHandler(t, time.Now().Add(time.Hour))
	pairHello(t, h2)
	wrong, _ := proto.NewMsg("pair", 1, proto.PairRequest{Pub: other.PublicKey})
	if got := pairErrCode(t, mustPairHandle(t, h2, wrong)); got != "pair_key_mismatch" {
		t.Fatalf("mismatch code %q", got)
	}
}

func TestMemoryPairStoreConcurrentOneShot(t *testing.T) {
	m := pairTestMaterial(t)
	store, err := NewMemoryPairStore(PairRecord{PairID: m.PairID, PublicKey: m.PublicKey})
	if err != nil {
		t.Fatal(err)
	}
	a := PairAttempt{PairID: m.PairID, PublicKey: m.PublicKey, Fingerprint: m.Fingerprint, At: time.Now()}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, e := store.ConsumePair(context.Background(), a)
			results <- e
		}()
	}
	wg.Wait()
	close(results)
	var ok, used bool
	for err := range results {
		if err == nil {
			ok = true
		}
		if errors.Is(err, ErrPairUsed) {
			used = true
		}
	}
	if !ok || !used {
		t.Fatalf("concurrent consume results missing success/used: ok=%v used=%v", ok, used)
	}
}

type blockingPairConsumer struct {
	calls   atomic.Int32
	started chan struct{}
	release chan struct{}
}

func (c *blockingPairConsumer) ConsumePair(ctx context.Context, attempt PairAttempt) (PairReceipt, error) {
	c.calls.Add(1)
	select {
	case <-c.started:
	default:
		close(c.started)
	}
	select {
	case <-c.release:
		return PairReceipt{PairID: attempt.PairID, Fingerprint: attempt.Fingerprint, ConsumedAt: attempt.At}, nil
	case <-ctx.Done():
		return PairReceipt{}, ctx.Err()
	}
}

func TestPairFrameHandlerSerializesInjectedConsumer(t *testing.T) {
	m := pairTestMaterial(t)
	c := &blockingPairConsumer{started: make(chan struct{}), release: make(chan struct{})}
	h, err := NewPairFrameHandler(m.PairID, c)
	if err != nil {
		t.Fatal(err)
	}
	pairHello(t, h)
	req1, _ := proto.NewMsg("pair", 1, proto.PairRequest{Pub: m.PublicKey})
	req2, _ := proto.NewMsg("pair", 2, proto.PairRequest{Pub: m.PublicKey})
	results := make(chan proto.Msg, 2)
	go func() { r, _ := h.Handle(context.Background(), req1); results <- r }()
	<-c.started
	go func() { r, _ := h.Handle(context.Background(), req2); results <- r }()
	time.Sleep(10 * time.Millisecond)
	if got := c.calls.Load(); got != 1 {
		t.Fatalf("consumer called concurrently: %d", got)
	}
	close(c.release)
	var replies, used int
	for range 2 {
		r := <-results
		switch r.T {
		case "reply":
			replies++
		case "error":
			if pairErrCode(t, r) == "pair_used" {
				used++
			}
		}
	}
	if replies != 1 || used != 1 || c.calls.Load() != 1 {
		t.Fatalf("replies=%d used=%d calls=%d", replies, used, c.calls.Load())
	}
}
