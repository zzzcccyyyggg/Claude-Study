package gate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
)

// ErrPairRecordPath identifies a pending pair record that cannot be safely
// consumed. The record must be an absolute regular file below a directory
// tree without symlinked ancestors.
var ErrPairRecordPath = errors.New("pair record must be an absolute regular file without symlink")

// FilePairConsumer adds a conservative, one-shot filesystem transaction to a
// PairConsumer. It is suitable for the pending pair file handed to a forced
// compute-gate command. The file is renamed to a same-directory tombstone
// before the injected consumer runs. A rejected attempt restores the record.
// A successful attempt removes the tombstone. A crash leaves the tombstone,
// which blocks reuse until an operator explicitly reviews it.
//
// This component does not open SSH, write authorized_keys, or create a station
// identity. Those effects remain outside the protocol boundary.
type FilePairConsumer struct {
	mu       sync.Mutex
	path     string
	consumer PairConsumer
}

// NewFilePairConsumer validates path and wraps an injected pair consumer.
func NewFilePairConsumer(path string, consumer PairConsumer) (*FilePairConsumer, error) {
	if err := ValidatePairRecordPath(path); err != nil || consumer == nil {
		if err != nil {
			return nil, err
		}
		return nil, ErrPairNoConsumer
	}
	return &FilePairConsumer{path: path, consumer: consumer}, nil
}

// ValidatePairRecordPath validates the leaf and every ancestor without
// following symlinks. The explicit absolute path also prevents a caller from
// moving the transaction to an implicit working-directory location.
func ValidatePairRecordPath(path string) error {
	if path == "" || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return ErrPairRecordPath
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return ErrPairRecordPath
	}
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		parent, err := os.Lstat(dir)
		if err != nil || parent.Mode()&os.ModeSymlink != 0 || !parent.IsDir() {
			return ErrPairRecordPath
		}
		up := filepath.Dir(dir)
		if up == dir {
			break
		}
	}
	return nil
}

// ConsumePair performs the same-directory rename transaction around the
// injected consumer. Only one local caller can hold the transaction at once.
func (c *FilePairConsumer) ConsumePair(ctx context.Context, attempt PairAttempt) (PairReceipt, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return PairReceipt{}, err
	}
	if c == nil || c.consumer == nil {
		return PairReceipt{}, ErrPairNoConsumer
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ValidatePairRecordPath(c.path); err != nil {
		return PairReceipt{}, err
	}
	tombstone := c.path + ".consuming"
	if _, err := os.Lstat(tombstone); err == nil {
		return PairReceipt{}, errors.New("pair record is already being consumed")
	} else if !errors.Is(err, os.ErrNotExist) {
		return PairReceipt{}, err
	}
	if err := os.Rename(c.path, tombstone); err != nil {
		return PairReceipt{}, err
	}
	receipt, err := c.consumer.ConsumePair(ctx, attempt)
	if err != nil {
		if restoreErr := os.Rename(tombstone, c.path); restoreErr != nil {
			return PairReceipt{}, errors.Join(err, restoreErr)
		}
		return PairReceipt{}, err
	}
	if err := os.Remove(tombstone); err != nil {
		return PairReceipt{}, err
	}
	return receipt, nil
}
