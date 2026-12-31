package gate

// Pair frame handling is an opt-in protocol boundary. It models the frames
// sent after sshd has already selected the forced command
// `compute-gate --pair <pairID>`. It does not open SSH, write authorized_keys,
// change a root account, or make a network connection.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strings"
	"sync"
	"time"

	"wscompute/pcagent"
	"wscompute/proto"
)

var pairIDPattern = regexp.MustCompile(`^[0-9a-f]{16}$`)

var (
	ErrPairNotFound    = errors.New("pair record not found")
	ErrPairExpired     = errors.New("pair record expired")
	ErrPairUsed        = errors.New("pair record already consumed")
	ErrPairKeyMismatch = errors.New("pair public key mismatch")
	ErrPairInvalid     = errors.New("invalid pair record")
	ErrPairNoConsumer  = errors.New("pair consumer is not configured")
)

// PairAttempt is the normalized, locally authenticated portion of a pair
// frame. PublicKey contains exactly two OpenSSH fields and Fingerprint is the
// SHA-256 fingerprint of its SSH public-key blob.
type PairAttempt struct {
	PairID      string
	PublicKey   string
	Fingerprint string
	At          time.Time
}

// PairReceipt is returned by an injected consumer after it accepts a pair.
// A consumer must be one-shot. The in-memory implementation below is useful
// for tests and fixtures, but production callers should inject their own
// durable transaction.
type PairReceipt struct {
	PairID      string
	Fingerprint string
	ConsumedAt  time.Time
}

// PairConsumer is the only side-effect boundary. It can be implemented by a
// durable registration transaction or by a test fake. The handler itself does
// not persist anything.
type PairConsumer interface {
	ConsumePair(context.Context, PairAttempt) (PairReceipt, error)
}

// PairConsumerFunc adapts a function to PairConsumer.
type PairConsumerFunc func(context.Context, PairAttempt) (PairReceipt, error)

func (f PairConsumerFunc) ConsumePair(ctx context.Context, a PairAttempt) (PairReceipt, error) {
	if f == nil {
		return PairReceipt{}, ErrPairNoConsumer
	}
	return f(ctx, a)
}

// PairFrameHandler handles the original selftest sequence: station hello,
// gate hello, then one pair frame and one reply. It is intentionally separate
// from Replay.AttachLocal, which is the normal station-status connection.
type PairFrameHandler struct {
	PairID  string
	Agent   string
	Consume PairConsumer
	Now     func() time.Time

	mu       sync.Mutex
	pairMu   sync.Mutex
	hello    bool
	consumed bool
}

// NewPairFrameHandler creates an explicit pair-mode handler. PairID is the
// forced-command argument and must be the original 16 lowercase hex chars.
func NewPairFrameHandler(pairID string, consumer PairConsumer) (*PairFrameHandler, error) {
	if !pairIDPattern.MatchString(pairID) || consumer == nil {
		return nil, ErrPairInvalid
	}
	return &PairFrameHandler{PairID: pairID, Agent: "compute-gate/1", Consume: consumer, Now: time.Now}, nil
}

// Handle consumes one protocol frame and returns a protocol reply. Protocol
// rejections are returned as error frames with a nil Go error. A Go error is
// reserved for a failed reply encoding or an unavailable injected consumer.
func (h *PairFrameHandler) Handle(ctx context.Context, m proto.Msg) (proto.Msg, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return pairError(m.ID, "pair_cancelled", "配对请求已取消")
	}
	if h == nil || !pairIDPattern.MatchString(h.PairID) || h.Consume == nil {
		return pairError(m.ID, "pair_not_configured", "配对入口未配置")
	}
	switch m.T {
	case "hello":
		return h.handleHello(m)
	case "pair":
		return h.handlePair(ctx, m)
	default:
		return pairError(m.ID, "pair_bad_frame", "配对模式不支持此帧")
	}
}

func (h *PairFrameHandler) handleHello(m proto.Msg) (proto.Msg, error) {
	if m.ID != 0 {
		return pairError(m.ID, "bad_hello", "hello 编号必须为零")
	}
	var peer proto.Hello
	if strictPairObject(m.Body, &peer, "role", "max", "min", "agent", "caps", "purpose", "slot") != nil {
		return pairError(m.ID, "bad_hello", "hello 帧无效")
	}
	if peer.Role != "station" || peer.Min < 1 || peer.Max < peer.Min || peer.Max < 1 {
		return pairError(m.ID, "bad_hello", "算力站 hello 无效")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.hello {
		return pairError(m.ID, "bad_hello", "hello 只能发送一次")
	}
	h.hello = true
	agent := h.Agent
	if agent == "" {
		agent = "compute-gate/1"
	}
	return proto.NewMsg("hello", 0, proto.Hello{Role: "gate", Min: 1, Max: 1, Agent: agent})
}

func (h *PairFrameHandler) handlePair(ctx context.Context, m proto.Msg) (proto.Msg, error) {
	if m.ID == 0 {
		return pairError(m.ID, "bad_request", "pair 编号无效")
	}
	// Serialize the injected consumer as well as the final consumed flag. A
	// durable caller should still use an atomic transaction, but an injected
	// callback must never receive two concurrent attempts for the same one-shot
	// forced command.
	h.pairMu.Lock()
	defer h.pairMu.Unlock()
	h.mu.Lock()
	ready, done := h.hello, h.consumed
	h.mu.Unlock()
	if !ready {
		return pairError(m.ID, "bad_sequence", "必须先发送 hello")
	}
	if done {
		return pairError(m.ID, "pair_used", "一次性配对凭据已使用")
	}
	var req proto.PairRequest
	if strictPairObject(m.Body, &req, "pub") != nil {
		return pairError(m.ID, "bad_request", "pair 帧无效")
	}
	canonical, fingerprint, err := pairPublicKey(req.Pub)
	if err != nil {
		return pairError(m.ID, "bad_request", "公钥无效")
	}
	now := time.Now()
	if h.Now != nil {
		now = h.Now()
	}
	attempt := PairAttempt{PairID: h.PairID, PublicKey: canonical, Fingerprint: fingerprint, At: now}
	receipt, err := h.Consume.ConsumePair(ctx, attempt)
	if err != nil {
		return pairStoreError(m.ID, err)
	}
	if receipt.PairID != "" && receipt.PairID != h.PairID || receipt.Fingerprint != "" && receipt.Fingerprint != fingerprint {
		return pairError(m.ID, "pair_rejected", "配对回执无效")
	}
	h.mu.Lock()
	h.consumed = true
	h.mu.Unlock()
	return proto.NewMsg("reply", m.ID, proto.PairReply{Fingerprint: fingerprint})
}

func pairStoreError(id uint64, err error) (proto.Msg, error) {
	code := "pair_rejected"
	switch {
	case errors.Is(err, ErrPairNotFound):
		code = "pair_unknown"
	case errors.Is(err, ErrPairExpired):
		code = "pair_expired"
	case errors.Is(err, ErrPairUsed):
		code = "pair_used"
	case errors.Is(err, ErrPairKeyMismatch):
		code = "pair_key_mismatch"
	case errors.Is(err, ErrPairNoConsumer):
		code = "pair_not_configured"
	}
	return pairError(id, code, "配对请求被拒绝")
}

func pairError(id uint64, code, msg string) (proto.Msg, error) {
	return proto.NewMsg("error", id, proto.ErrorBody{Code: code, Msg: msg})
}

// PairRecord is an expected one-time registration held by a PairStore. A
// zero ExpiresAt is the explicit forever sentinel used by the recovered
// deployment; consumed records still cannot be reused.
type PairRecord struct {
	PairID      string
	PublicKey   string
	Fingerprint string
	ExpiresAt   time.Time
	Consumed    bool
}

// MemoryPairStore is a concurrency-safe fake store. It is deliberately
// process-local and never writes an authorized_keys file.
type MemoryPairStore struct {
	mu      sync.Mutex
	records map[string]PairRecord
}

func NewMemoryPairStore(records ...PairRecord) (*MemoryPairStore, error) {
	s := &MemoryPairStore{records: make(map[string]PairRecord, len(records))}
	for _, r := range records {
		if err := s.Add(r); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *MemoryPairStore) Add(record PairRecord) error {
	if s == nil || !pairIDPattern.MatchString(record.PairID) {
		return ErrPairInvalid
	}
	canonical, fingerprint, err := pairPublicKey(record.PublicKey)
	if err != nil {
		return ErrPairInvalid
	}
	if record.Fingerprint != "" && record.Fingerprint != fingerprint {
		return ErrPairInvalid
	}
	record.PublicKey, record.Fingerprint = canonical, fingerprint
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.records == nil {
		s.records = make(map[string]PairRecord)
	}
	if _, exists := s.records[record.PairID]; exists {
		return ErrPairInvalid
	}
	s.records[record.PairID] = record
	return nil
}

func (s *MemoryPairStore) ConsumePair(ctx context.Context, attempt PairAttempt) (PairReceipt, error) {
	if err := ctx.Err(); err != nil {
		return PairReceipt{}, err
	}
	if s == nil {
		return PairReceipt{}, ErrPairNoConsumer
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.records[attempt.PairID]
	if !ok {
		return PairReceipt{}, ErrPairNotFound
	}
	if record.Consumed {
		return PairReceipt{}, ErrPairUsed
	}
	if !attempt.At.IsZero() && !record.ExpiresAt.IsZero() && !attempt.At.Before(record.ExpiresAt) {
		return PairReceipt{}, ErrPairExpired
	}
	if record.PublicKey != attempt.PublicKey || record.Fingerprint != attempt.Fingerprint {
		return PairReceipt{}, ErrPairKeyMismatch
	}
	record.Consumed = true
	s.records[attempt.PairID] = record
	at := attempt.At
	if at.IsZero() {
		at = time.Now()
	}
	return PairReceipt{PairID: attempt.PairID, Fingerprint: record.Fingerprint, ConsumedAt: at}, nil
}

func pairPublicKey(public string) (string, string, error) {
	fields := strings.Fields(public)
	if len(fields) != 2 || fields[0] != pcagent.SSHEd25519 {
		return "", "", ErrPairInvalid
	}
	line, err := pcagent.StationAuthorizedKeyLine(public, 1, nil)
	if err != nil {
		return "", "", ErrPairInvalid
	}
	entry, err := pcagent.ParseComputeAuthorizedKey(line)
	if err != nil {
		return "", "", ErrPairInvalid
	}
	blob, err := base64.StdEncoding.DecodeString(entry.Blob)
	if err != nil {
		return "", "", ErrPairInvalid
	}
	sum := sha256.Sum256(blob)
	return pcagent.SSHEd25519 + " " + entry.Blob, "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:]), nil
}

// strictPairObject rejects unknown, duplicate, trailing and non-object JSON
// fields. json.Decoder alone accepts a second value and silently overwrites a
// duplicate key, so the key scan is intentional protocol hardening.
func strictPairObject(body []byte, out any, allowed ...string) error {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '{' || len(trimmed) > 32<<10 {
		return ErrPairInvalid
	}
	allow := make(map[string]bool, len(allowed))
	for _, key := range allowed {
		allow[key] = true
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return ErrPairInvalid
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return ErrPairInvalid
	}
	scan := json.NewDecoder(bytes.NewReader(trimmed))
	tok, err := scan.Token()
	if err != nil || tok != json.Delim('{') {
		return ErrPairInvalid
	}
	seen := make(map[string]bool, len(allowed))
	for scan.More() {
		tok, err = scan.Token()
		key, ok := tok.(string)
		if err != nil || !ok || !allow[key] || seen[key] {
			return ErrPairInvalid
		}
		seen[key] = true
		var value json.RawMessage
		if scan.Decode(&value) != nil {
			return ErrPairInvalid
		}
	}
	if _, err = scan.Token(); err != nil {
		return ErrPairInvalid
	}
	return nil
}

// Ensure PairConsumerFunc remains useful to callers without importing a
// concrete store. This compile-time assertion also catches accidental API
// drift when this boundary is edited.
var _ PairConsumer = PairConsumerFunc(nil)
