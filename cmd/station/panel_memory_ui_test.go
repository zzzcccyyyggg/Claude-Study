package main

import (
	"bytes"
	"encoding/json"
	"testing"

	"wscompute/workspace"
)

// Use the values shipped with the panel. The button should exercise the
// threshold exactly, independently of the workspace's configured quota.
func TestPanelMemoryUIFixture(t *testing.T) {
	js, err := panelAssets.ReadFile("panel/panel.js")
	if err != nil {
		t.Fatal(err)
	}
	_, raw, ok := bytes.Cut(js, []byte("const memorySample="))
	if !ok {
		t.Fatal("missing memory sample")
	}
	var sample workspace.MemorySample
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&sample); err != nil {
		t.Fatal(err)
	}
	got := sample.Reading("ws01")
	if got == nil || got.UsedMB != 3072 || got.HighMB == nil || *got.HighMB != 2560 ||
		got.FullAvg60 != 10 || got.FullAvg300 != 2.5 {
		t.Fatalf("unexpected panel memory observation: %+v", got)
	}
}
