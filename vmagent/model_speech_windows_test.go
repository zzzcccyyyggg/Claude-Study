//go:build windows && amd64 && stationmodels

package vmagent

import (
	"os"
	"testing"
)

// Optional local smoke test. Silence tests loading the exact offline model
// and completing an inference; it is not a transcription accuracy fixture.
func TestWindowsModelSpeech(t *testing.T) {
	dir := os.Getenv("WSCOMPUTE_MODEL_TOOLS")
	if dir == "" {
		t.Fatal("WSCOMPUTE_MODEL_TOOLS must be an absolute local directory")
	}
	f := newTestFolder(t, 1<<20)
	if e := f.UseWindowsTools(dir); e != nil {
		t.Fatal(e)
	}
	w, e := f.workspace()
	if e != nil {
		t.Fatal(e)
	}
	defer w.close()
	if e = w.root.WriteFile("audio.pcm", make([]byte, 32000), 0600); e != nil {
		t.Fatal(e)
	}
	if e = w.speechWave(t.Context()); e != nil {
		t.Fatal(e)
	}
	if e = w.runSpeech(t.Context(), []string{"素材/silence.wav", "en"}); e != nil {
		t.Fatal(e)
	}
	if info, e := w.root.Lstat("transcript.txt"); e != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		t.Fatal(info, e)
	}
	for _, name := range []string{"whisper-server.exe", "whisper-stream.exe", "whisper-bench.exe", "Release"} {
		if _, e = w.root.Lstat(name); !os.IsNotExist(e) {
			t.Fatal("unexpected bundle entry", name, e)
		}
	}
}
