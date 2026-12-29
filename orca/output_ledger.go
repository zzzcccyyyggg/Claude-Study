package orca

import (
	"encoding/hex"
	"strings"
)

// SentOutput is a metadata checkpoint only. A first-scan entry may lack
// a content digest and must never suppress a newer version by name alone.
type SentOutput struct {
	FileMeta
	SHA256 string
}

func (p *OutputPoller) Ledger() []SentOutput {
	p.mu.Lock()
	defer p.mu.Unlock()
	records := make([]SentOutput, 0, len(p.ledger))
	for _, e := range p.ledger {
		rec := SentOutput{FileMeta: e.meta}
		if e.hasContent {
			rec.SHA256 = hex.EncodeToString(e.digest[:])
		}
		records = append(records, rec)
	}
	return records
}

// RestoreLedger only initializes a fresh receiver. An existing empty ledger
// still means the first listing has been taken. Scans and retries start cold.
func (p *OutputPoller) RestoreLedger(records []SentOutput) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.started || len(p.ledger) != 0 || len(records) > historyLimit {
		return ErrInvalid
	}
	ledger := make([]outputEntry, len(records))
	for i, r := range records {
		if !outputName(r.FileMeta) || r.ModifiedNS < 0 {
			return ErrInvalid
		}
		entry := outputEntry{meta: r.FileMeta}
		if r.SHA256 != "" {
			if len(r.SHA256) != 64 || strings.ToLower(r.SHA256) != r.SHA256 {
				return ErrInvalid
			}
			if _, e := hex.Decode(entry.digest[:], []byte(r.SHA256)); e != nil {
				return ErrInvalid
			}
			entry.hasContent = true
		}
		ledger[i] = entry
	}
	p.started = true
	p.ledger = ledger
	return nil
}
