package vmagent

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"io"
	"testing"
	"wscompute/station"
)

func TestWaveSplit(t *testing.T) {
	f := newTestFolder(t, -1)
	for _, channels := range []int{1, 2} {
		h := waveHeader(480)
		if channels == 1 {
			binary.LittleEndian.PutUint32(h[4:], 36+960)
			binary.LittleEndian.PutUint16(h[22:], 1)
			binary.LittleEndian.PutUint32(h[28:], 96000)
			binary.LittleEndian.PutUint16(h[32:], 2)
			binary.LittleEndian.PutUint32(h[40:], 960)
		}
		data := append(h, make([]byte, 480*2*channels)...)
		if e := f.desktop.WriteFile("素材/空白.wav", data, 0600); e != nil {
			t.Fatal(e)
		}
		id := []string{"", "mono", "stereo"}[channels]
		q := station.TaskRequest{Task: "音频切分", Args: []string{"素材/空白.wav", "0.001", "0.007"}}
		r, e := f.perform(t.Context(), id, q)
		if e != nil || r.Finish(true) != nil {
			t.Fatal(e)
		}
		raw, e := f.desktop.ReadFile(r.Output.Path)
		if e != nil {
			t.Fatal(e)
		}
		z, e := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
		if e != nil || len(z.File) != 3 {
			t.Fatal(e)
		}
		for i, file := range z.File {
			fd, e := file.Open()
			if e != nil {
				t.Fatal(e)
			}
			b, e := io.ReadAll(fd)
			fd.Close()
			if e != nil {
				t.Fatal(e)
			}
			a, e := parseWave(bytes.NewReader(b), int64(len(b)))
			if e != nil || a.channels != 2 || a.frames != []int64{48, 288, 144}[i] {
				t.Fatal(i, a, e)
			}
		}
		q.Args[2] = "0.010"
		if _, e := f.perform(t.Context(), "invalid", q); e == nil {
			t.Fatal("end cut")
		}
		if _, e := parseWave(bytes.NewReader(data), int64(len(data)-2)); e == nil {
			t.Fatal("length mismatch")
		}
	}
}
