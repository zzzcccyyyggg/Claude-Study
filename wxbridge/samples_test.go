package wxbridge

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"image/png"
	"io"
	"strings"
	"testing"
)

func TestTextSampleSelection(t *testing.T) {
	if len(TextSamples("")) != 12 || len(TextSamples(" ,unknown")) != 0 {
		t.Fatal("catalog")
	}
	got := TextSamples(" t08, T01,t08,none ")
	if len(got) != 2 || got[0].ID != "T01" || got[1].ID != "T08" || !strings.Contains(got[1].Text, "\n    ") {
		t.Fatal(got)
	}
}

func TestFileSampleFormats(t *testing.T) {
	files, err := FileSamples("")
	if err != nil || len(files) != 6 {
		t.Fatal(err)
	}
	for _, f := range files {
		if f.Size == 0 || f.Size != len(f.Data) || sampleHash(f.Data) != f.SHA256 {
			t.Fatal(f.ID)
		}
		meta, err := json.Marshal(f)
		if err != nil || bytes.Contains(meta, []byte(`"data":`)) {
			t.Fatal(f.ID, err)
		}
		switch f.ID {
		case "I1", "I2":
			img, err := png.Decode(bytes.NewReader(f.Data))
			if err != nil || img.Bounds().Dx() != f.Dims[0] || img.Bounds().Dy() != f.Dims[1] {
				t.Fatal(f.ID, err)
			}
		case "F1":
			if strings.Count(string(f.Data), "F1") != 20 {
				t.Fatal(f.ID)
			}
		case "F2":
			_, tail, ok := strings.Cut(string(f.Data), "startxref\n")
			var offset int
			if _, err := fmt.Sscan(tail, &offset); !ok || err != nil || !strings.HasPrefix(string(f.Data[offset:]), "xref\n0 6\n") {
				t.Fatal("invalid cross reference table")
			}
			lines := strings.Split(string(f.Data[offset:]), "\n")
			for i := 1; i <= 5; i++ {
				var start int
				if _, err := fmt.Sscanf(lines[i+2], "%d", &start); err != nil || !strings.HasPrefix(string(f.Data[start:]), fmt.Sprintf("%d 0 obj", i)) {
					t.Fatal(i, err)
				}
			}
		case "F3", "F4":
			z, err := zip.NewReader(bytes.NewReader(f.Data), int64(f.Size))
			if err != nil || len(z.File) != map[string]int{"F3": 3, "F4": 1}[f.ID] {
				t.Fatal(err)
			}
			for _, entry := range z.File {
				if entry.Modified.Year() != 2026 || entry.Method != zip.Deflate {
					t.Fatal(entry.Name)
				}
				r, err := entry.Open()
				if err != nil {
					t.Fatal(err)
				}
				body, err := io.ReadAll(r)
				r.Close()
				if err != nil {
					t.Fatal(err)
				}
				if f.ID == "F3" {
					if err := xml.Unmarshal(body, &struct{}{}); err != nil {
						t.Fatal(err)
					}
				} else if entry.Name != "inside-F4.txt" || bytes.Count(body, []byte("F4")) != 10 {
					t.Fatal(entry.Name)
				}
			}
		}
		f.Data[0] ^= 255
		if f.Kind == "image" {
			f.Dims[0] = -1
		}
		next, err := FileSamples(" " + strings.ToLower(f.ID) + "," + f.ID)
		if err != nil || len(next) != 1 || next[0].SHA256 != f.SHA256 || next[0].Kind == "image" && next[0].Dims[0] < 0 {
			t.Fatal("cache leaked", f.ID)
		}
	}
}
