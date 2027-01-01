package gate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestFilePairConsumerRestoresRejectedRecord(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pair.json")
	if err := os.WriteFile(path, []byte(`{"pair_id":"0123456789abcdef"}`), 0600); err != nil {
		t.Fatal(err)
	}
	want := errors.New("rejected")
	c, err := NewFilePairConsumer(path, PairConsumerFunc(func(context.Context, PairAttempt) (PairReceipt, error) {
		return PairReceipt{}, want
	}))
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.ConsumePair(context.Background(), PairAttempt{PairID: "0123456789abcdef"})
	if !errors.Is(err, want) {
		t.Fatalf("consume error = %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("record was not restored: %v", err)
	}
	if _, err := os.Stat(path + ".consuming"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("tombstone remains: %v", err)
	}
}

func TestFilePairConsumerRemovesRecordAfterSuccess(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pair.json")
	if err := os.WriteFile(path, []byte(`{"pair_id":"0123456789abcdef"}`), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := NewFilePairConsumer(path, PairConsumerFunc(func(context.Context, PairAttempt) (PairReceipt, error) {
		return PairReceipt{PairID: "0123456789abcdef"}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.ConsumePair(context.Background(), PairAttempt{PairID: "0123456789abcdef"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("record remains: %v", err)
	}
	if _, err := os.Stat(path + ".consuming"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("tombstone remains: %v", err)
	}
}

func TestFilePairConsumerCanceledBeforeRename(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pair.json")
	if err := os.WriteFile(path, []byte(`{"pair_id":"0123456789abcdef"}`), 0600); err != nil {
		t.Fatal(err)
	}
	consumer := PairConsumerFunc(func(context.Context, PairAttempt) (PairReceipt, error) {
		return PairReceipt{}, context.Canceled
	})
	c, err := NewFilePairConsumer(path, consumer)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = c.ConsumePair(ctx, PairAttempt{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel error = %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("pre-cancel must not rename record: %v", err)
	}
}

func TestValidatePairRecordPathRejectsSymlinkAncestor(t *testing.T) {
	root := t.TempDir()
	actual := filepath.Join(root, "actual")
	if err := os.Mkdir(actual, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(actual, "pair.json")
	if err := os.WriteFile(path, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(actual, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := ValidatePairRecordPath(filepath.Join(link, "pair.json")); !errors.Is(err, ErrPairRecordPath) {
		t.Fatalf("symlink ancestor error = %v", err)
	}
}
