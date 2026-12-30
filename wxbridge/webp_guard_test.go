package wxbridge

import (
	"archive/zip"
	"bytes"
	"encoding/hex"
	"testing"
	"time"
)

func TestWebPGuardTruncated(t *testing.T) {
	// Complete RIFF and VP8L sizes, but only eight bytes of the compressed image.
	src, err := hex.DecodeString("5249464614000000574542505650384c080000002f024000102f4024")
	if err != nil {
		t.Fatal(err)
	}
	if old, ok := pictureWebP(src); !ok || !bytes.Equal(old, src) {
		t.Fatal("old container-only check must accept this fixture")
	}
	if out, ok := PreparePicture(src, "webp"); ok || out != nil {
		t.Fatal("undecodable frame accepted")
	}
}

func TestWebPGuardNames(t *testing.T) {
	data, err := hex.DecodeString("524946461e000000574542505650384c110000002f0240001007508a2214a5c88188e87f0000")
	if err != nil {
		t.Fatal(err)
	}
	b := &Bridge{names: map[string][32]byte{}}
	f, why := b.prepare(time.Time{}, Attachment{Name: "Cafe\u0301.WeBp", Data: data})
	if why != "" || f.Name != "Café.webp" || !bytes.Equal(f.Data, data) {
		t.Fatalf("unexpected file %q (%q)", f.Name, why)
	}
	f.Data[0] = 0
	if data[0] != 'R' {
		t.Fatal("shared input storage")
	}
	bad := Attachment{Name: "photo.GİF", Data: []byte("GIF89a")}
	if got := CheckInbound(time.Time{}, 1, bad); got.Reason != "name-ext-mismatch" {
		t.Fatal(got)
	}
	if _, why, _ := checkOutput(bad); why != "name-ext-mismatch" {
		t.Fatal(why)
	}
}

func TestWebPGuardOfficePriority(t *testing.T) {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	add := func(name string) {
		t.Helper()
		if _, err := w.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store}); err != nil {
			t.Fatal(err)
		}
	}
	finish := func() []byte {
		t.Helper()
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	add("[Content_Types].xml")
	add("word/document.xml")
	add("xl/workbook.xml")
	add("ppt/slides/slide.xml")
	f := Attachment{Name: "mixed.docx", Data: finish()}
	if got := CheckInbound(time.Time{}, 1, f); got.Type != "docx" || !EligibleOutput(f) || EligibleRecordedOutput(f, true) {
		t.Fatalf("mixed archive %+v", got)
	}
	f.Name = "mixed.pptx"
	if EligibleOutput(f) || !EligibleRecordedOutput(f, true) {
		t.Fatal("history used the current Office priority")
	}
	buf.Reset()
	w = zip.NewWriter(&buf)
	add("[Content_Types].xml")
	add("xl/workbook.xml")
	for i := 2; i < 20000; i++ {
		add("f")
	}
	add("word/document.xml")
	f = Attachment{Name: "large.xlsx", Data: finish()}
	if got := CheckInbound(time.Time{}, 2, f); got.Type != "xlsx" || !EligibleOutput(f) || EligibleRecordedOutput(f, true) {
		t.Fatalf("large archive %+v", got)
	}
}
