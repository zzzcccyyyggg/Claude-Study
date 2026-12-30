//go:build windows && amd64 && stationtools

package vmagent

import (
	"os"
	"testing"
)

func TestWindowsQueryInputs(t *testing.T) {
	f := newTestFolder(t, -1)
	if err := f.UseWindowsTableTool(os.Getenv("WSCOMPUTE_TABLE_TOOLS")); err != nil {
		t.Fatal(err)
	}
	testQueryInputProbe(t, f)
	testQueryInputJoin(t, f)
}
