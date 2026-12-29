package vmagent

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"wscompute/station"
)

func TestSpeechArgsAndSignal(t *testing.T) {
	for _, lang := range []string{"", "zh", "en", "auto"} {
		q := []string{"素材/-o.wav"}
		if lang == "" {
			lang = "zh"
		} else {
			q = append(q, lang)
		}
		a, e := speechArgs(q)
		if e != nil || len(a) != 12 || (a[6] != "1" && a[6] != "2") || !slices.Equal(a, []string{"-m", speechModel, "-ng", "-l", lang, "-t", a[6], "-otxt", "-of", "transcript", "-f", "audio.wav"}) {
			t.Fatal(a, e)
		}
	}
	for _, q := range [][]string{nil, {"test.wav", "-h"}, {"test.wav", "zh", "extra"}} {
		if _, e := speechArgs(q); e != errFolderRequest {
			t.Fatal(q, e)
		}
	}
	f := newTestFolder(t, 1<<20)
	w, e := f.workspace()
	if e != nil {
		t.Fatal(e)
	}
	defer w.close()
	b := make([]byte, 32770)
	for _, x := range []int16{-33, -32, 0, 32, 33} {
		binary.LittleEndian.PutUint16(b[32768:], uint16(x))
		if e = w.root.WriteFile("audio.pcm", b, 0600); e != nil {
			t.Fatal(e)
		}
		var want error
		if x >= -32 && x <= 32 {
			want = errNoSpeech
		}
		if e = w.requireSpeech(t.Context()); e != want {
			t.Fatal(x, e)
		}
	}
}
func TestSpeechRejectUnverifiedTools(t *testing.T) {
	f := newTestFolder(t, 1<<20)
	w, e := f.workspace()
	if e != nil {
		t.Fatal(e)
	}
	defer w.close()
	if e = w.unpackSpeechCLI(t.Context(), make([]byte, speechBundleSize)); e != errToolChanged {
		t.Fatal(e)
	}
	tools := filepath.Join(t.TempDir(), "windows-amd64")
	if e = os.Mkdir(tools, 0700); e != nil {
		t.Fatal(e)
	}
	anchor := filepath.Join(tools, "ffmpeg.exe")
	if e = os.WriteFile(anchor, nil, 0600); e != nil {
		t.Fatal(e)
	}
	info, e := os.Stat(anchor)
	if e != nil {
		t.Fatal(e)
	}
	w.tools = &desktopTools{files: map[string]verifiedFile{"ffmpeg.exe": {file: anchor, info: info}}}
	if e = w.speechTools(t.Context()); e == nil || !strings.Contains(e.Error(), speechBundle) {
		t.Fatal(e)
	}
	pin, ok := station.LookupTool("whisper-1.8.2-windows-amd64")
	if !ok {
		t.Fatal("missing CLI pin")
	}
	if e = os.WriteFile(filepath.Join(tools, speechCLI), make([]byte, pin.Size), 0600); e != nil {
		t.Fatal(e)
	}
	if e = w.speechTools(t.Context()); e != errToolChanged {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if e = w.speechTools(ctx); e != context.Canceled {
		t.Fatal(e)
	}
}
func TestSpeechTranscriptCommit(t *testing.T) {
	f := newTestFolder(t, 1<<20)
	w, e := f.workspace()
	if e != nil {
		t.Fatal(e)
	}
	defer w.close()
	id := "abcdefghijklmnopqrstuvwx23"
	for _, s := range []string{"\ufeff\n ", "\xff", strings.Repeat("a", 1<<20+1)} {
		if e = w.root.WriteFile("transcript.txt", []byte(s), 0600); e != nil {
			t.Fatal(e)
		}
		if r, err := w.speechResult(t.Context(), id); err == nil || r.Output != nil {
			t.Fatal("invalid transcript")
		}
	}
	if e = w.root.WriteFile("transcript.txt", []byte("\ufeff 文本检查 \r\n"), 0600); e != nil {
		t.Fatal(e)
	}
	for _, accept := range []bool{false, true} {
		r, err := w.speechResult(t.Context(), id)
		if err != nil || r.Output == nil || r.Output.Path != "成果/transcript-"+id+".txt" {
			t.Fatal(r, err)
		}
		if _, err = f.desktop.Stat(r.Output.Path); !os.IsNotExist(err) {
			t.Fatal("premature publication")
		}
		if err = r.Finish(accept); err != nil {
			t.Fatal(err)
		}
	}
	got, e := f.desktop.ReadFile("成果/transcript-" + id + ".txt")
	if e != nil || string(got) != "文本检查" || f.AddedBytes() != int64(len(got)) {
		t.Fatal(e)
	}
}
