// The recovered handlers can only be started in explicit offline mode.
// Use either stdin or an explicit local Unix control socket in the guest.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"
	"wscompute/gate"
	"wscompute/internal/localpair"
	"wscompute/proto"
)

func serve(r io.Reader, w io.Writer, s *gate.Replay) error {
	for {
		req, err := proto.ReadMsg(r)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		resp, err := s.Handle(req)
		if err != nil {
			return err
		}
		if err = proto.WriteMsg(w, resp); err != nil {
			return err
		}
	}
}

// servePair runs the forced-command protocol after an SSH layer has already
// selected compute-gate --pair. The caller supplies all persistence through an
// explicit local consumer. This helper never opens SSH or writes a key file,
// and is intentionally separate from the normal Replay path.
func servePair(ctx context.Context, r io.Reader, w io.Writer, h *gate.PairFrameHandler) error {
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		req, err := proto.ReadMsg(r)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		resp, err := h.Handle(ctx, req)
		if err != nil {
			return err
		}
		if err := proto.WriteMsg(w, resp); err != nil {
			return err
		}
		// Pair registration is a one-shot forced command. Close the stream after
		// the successful reply so a caller cannot reuse the process for another
		// station without a fresh pair record.
		if resp.T == "reply" {
			return nil
		}
	}
}

type pairRecordFile struct {
	PairID      string     `json:"pair_id"`
	PublicKey   string     `json:"public_key"`
	Fingerprint string     `json:"fingerprint"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	Consumed    bool       `json:"consumed,omitempty"`
}

func loadPairStore(path, pairID string) (*gate.MemoryPairStore, error) {
	if path == "" || pairID == "" {
		return nil, errors.New("pair record path and pair id are required")
	}
	if err := gate.ValidatePairRecordPath(path); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var file pairRecordFile
	if err := decodePairRecord(b, &file); err != nil {
		return nil, err
	}
	if file.PairID != pairID {
		return nil, errors.New("pair record id does not match command")
	}
	return gate.NewMemoryPairStore(gate.PairRecord{
		PairID:      file.PairID,
		PublicKey:   file.PublicKey,
		Fingerprint: file.Fingerprint,
		ExpiresAt:   valueTime(file.ExpiresAt),
		Consumed:    file.Consumed,
	})
}

func decodePairRecord(b []byte, out *pairRecordFile) error {
	trimmed := bytes.TrimSpace(b)
	if len(trimmed) == 0 || len(trimmed) > 32<<10 || trimmed[0] != '{' {
		return errors.New("invalid pair record: expected object")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("invalid pair record: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("invalid pair record: trailing data")
	}
	allowed := map[string]bool{"pair_id": true, "public_key": true, "fingerprint": true, "expires_at": true, "consumed": true}
	scan := json.NewDecoder(bytes.NewReader(trimmed))
	tok, err := scan.Token()
	if err != nil || tok != json.Delim('{') {
		return errors.New("invalid pair record: expected object")
	}
	seen := make(map[string]bool, len(allowed))
	for scan.More() {
		tok, err := scan.Token()
		key, ok := tok.(string)
		if err != nil || !ok || !allowed[key] || seen[key] {
			return errors.New("invalid pair record: duplicate or unknown field")
		}
		seen[key] = true
		var value json.RawMessage
		if err := scan.Decode(&value); err != nil {
			return errors.New("invalid pair record: malformed field")
		}
	}
	if tok, err := scan.Token(); err != nil || tok != json.Delim('}') {
		return errors.New("invalid pair record: trailing data")
	}
	return nil
}

func valueTime(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

func runPair(args []string, in io.Reader, out io.Writer) error {
	if len(args) != 5 || (args[1] != "-pair" && args[1] != "--pair") || (args[3] != "-pair-record" && args[3] != "--pair-record") {
		return errors.New("usage: compute-gate --pair PAIR_ID --pair-record RECORD.json")
	}
	store, err := loadPairStore(args[4], args[2])
	if err != nil {
		return err
	}
	consumer, err := gate.NewFilePairConsumer(args[4], store)
	if err != nil {
		return err
	}
	h, err := gate.NewPairFrameHandler(args[2], consumer)
	if err != nil {
		return err
	}
	return servePair(context.Background(), in, out, h)
}

func run() error {
	args := os.Args
	if len(args) >= 2 && (args[1] == "-pair" || args[1] == "--pair") {
		return runPair(args, os.Stdin, os.Stdout)
	}
	var policy string
	if len(args) == 9 && args[7] == "-policy" && args[8] != "" {
		policy = args[8]
		args = args[:7]
	}
	if (len(args) != 3 && len(args) != 5 && len(args) != 7) || args[1] != "-replay" || (len(args) >= 5 && args[3] != "-local-fd") || (len(args) == 7 && args[5] != "-listen") {
		return errors.New("usage: compute-gate -replay fixture.json [-local-fd N [-listen UNIX_PATH [-policy POLICY_JSON]]] | --pair PAIR_ID --pair-record RECORD.json")
	}
	data, err := os.ReadFile(args[2])
	if err != nil {
		return err
	}
	var state gate.Replay
	if err = json.Unmarshal(data, &state); err != nil {
		return err
	}
	stream := stdio{in: os.Stdin, out: os.Stdout}
	if len(args) >= 5 {
		c, err := localpair.FromFD(args[4])
		if err != nil {
			return err
		}
		if err = state.AttachLocal(c); err != nil {
			return err
		}
		defer state.Close()
	}
	if len(args) == 7 {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() { _, _ = io.Copy(io.Discard, os.Stdin); cancel() }()
		encoder := json.NewEncoder(os.Stdout)
		var mu sync.Mutex
		return state.ServeLocalPolicy(ctx, args[6], policy, func(t gate.Traffic) {
			mu.Lock()
			defer mu.Unlock()
			if encoder.Encode(t) != nil {
				cancel()
			}
		})
	}
	return serve(stream.in, stream.out, &state)
}
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
