package main

import (
	"path/filepath"
	"testing"
)

func TestStationRunLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "station.lock")
	lock, err := lockStation(path)
	if err != nil {
		t.Fatal(err)
	}
	if duplicate, err := lockStation(path); err == nil {
		_ = duplicate.Close()
		_ = lock.Close()
		t.Fatal("duplicate station acquired the lock")
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := lockStation(path)
	if err != nil {
		t.Fatal(err)
	}
	_ = reopened.Close()
}
