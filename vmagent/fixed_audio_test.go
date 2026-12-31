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
			if e != nil || a.channels != 2 || a.sampleRate != 48000 || a.frames != []int64{48, 288, 144}[i] {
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

func TestWaveSplitSampleRates(t *testing.T) {
	for _, tc := range []struct {
		rate     int64
		channels int
	}{
		{44100, 1},
		{96000, 2},
	} {
		f := newTestFolder(t, -1)
		const durationMS = int64(100)
		frames := tc.rate * durationMS / 1000
		h := waveHeader(frames, tc.rate)
		if tc.channels == 1 {
			binary.LittleEndian.PutUint32(h[4:], uint32(36+frames*2))
			binary.LittleEndian.PutUint16(h[22:], 1)
			binary.LittleEndian.PutUint32(h[28:], uint32(tc.rate*2))
			binary.LittleEndian.PutUint16(h[32:], 2)
			binary.LittleEndian.PutUint32(h[40:], uint32(frames*2))
		}
		data := append(h, make([]byte, frames*int64(tc.channels)*2)...)
		if e := f.desktop.WriteFile("素材/多采样率.wav", data, 0600); e != nil {
			t.Fatal(e)
		}
		q := station.TaskRequest{Task: "音频切分", Args: []string{"素材/多采样率.wav", "0.001", "0.007"}}
		r, e := f.perform(t.Context(), "rate", q)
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
		firstCut := tc.rate / 1000
		secondCut := tc.rate * 7 / 1000
		expected := []int64{firstCut, secondCut - firstCut, frames - secondCut}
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
			if e != nil || a.channels != 2 || a.sampleRate != tc.rate || a.frames != expected[i] {
				t.Fatalf("rate=%d channels=%d part=%d: %+v %v, want frames=%d", tc.rate, tc.channels, i, a, e, expected[i])
			}
		}
	}
}

func waveExtensibleHeader(frames, rate, channels int64) []byte {
	const formatSize = 40
	dataSize := frames * channels * 2
	b := make([]byte, 12+8+formatSize+8+dataSize)
	le := binary.LittleEndian
	copy(b, "RIFF")
	le.PutUint32(b[4:], uint32(len(b)-8))
	copy(b[8:], "WAVE")
	copy(b[12:], "fmt ")
	le.PutUint32(b[16:], formatSize)
	le.PutUint16(b[20:], 0xfffe)
	le.PutUint16(b[22:], uint16(channels))
	le.PutUint32(b[24:], uint32(rate))
	le.PutUint32(b[28:], uint32(rate*channels*2))
	le.PutUint16(b[32:], uint16(channels*2))
	le.PutUint16(b[34:], 16)
	le.PutUint16(b[36:], 22)
	le.PutUint16(b[38:], 16)
	// WAVE_SUBFORMAT_PCM in little-endian GUID form.
	copy(b[44:], []byte{1, 0, 0, 0, 0, 0, 16, 0, 128, 0, 0, 170, 0, 56, 155, 113})
	data := 12 + 8 + formatSize
	copy(b[data:], "data")
	le.PutUint32(b[data+4:], uint32(dataSize))
	return b
}

func TestWaveSplitExtensiblePCM(t *testing.T) {
	f := newTestFolder(t, -1)
	data := waveExtensibleHeader(480, 48000, 2)
	if err := f.desktop.WriteFile("素材/extensible.wav", data, 0600); err != nil {
		t.Fatal(err)
	}
	parsed, err := parseWave(bytes.NewReader(data), int64(len(data)))
	if err != nil || parsed.channels != 2 || parsed.sampleRate != 48000 || parsed.frames != 480 {
		t.Fatalf("parse extensible: %+v %v", parsed, err)
	}
	q := station.TaskRequest{Task: "音频切分", Args: []string{"素材/extensible.wav", "0.001", "0.007"}}
	r, err := f.perform(t.Context(), "extensible", q)
	if err != nil || r.Finish(true) != nil {
		t.Fatal(err)
	}
	raw, err := f.desktop.ReadFile(r.Output.Path)
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil || len(z.File) != 3 {
		t.Fatalf("split extensible: %v files=%d", err, len(z.File))
	}
	if _, err := parseWaveFromZip(z.File[0]); err != nil {
		t.Fatal(err)
	}
	bad := append([]byte(nil), data...)
	bad[44] = 3
	if _, err := parseWave(bytes.NewReader(bad), int64(len(bad))); err == nil {
		t.Fatal("accepted non-PCM extensible subtype")
	}
}

func parseWaveFromZip(file *zip.File) (waveAudio, error) {
	fd, err := file.Open()
	if err != nil {
		return waveAudio{}, err
	}
	b, err := io.ReadAll(fd)
	fd.Close()
	if err != nil {
		return waveAudio{}, err
	}
	return parseWave(bytes.NewReader(b), int64(len(b)))
}

func TestWaveSplitRejectsUnsupportedRate(t *testing.T) {
	h := waveHeader(480, 4000)
	data := append(h, make([]byte, 480*4)...)
	if _, e := parseWave(bytes.NewReader(data), int64(len(data))); e == nil {
		t.Fatal("unsupported sample rate")
	}
}
