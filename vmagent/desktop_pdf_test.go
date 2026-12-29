package vmagent

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"io"
	"io/fs"
	"os"
	"reflect"
	"strings"
	"testing"
	"wscompute/station"
)

// A self-contained PDF with ordinary page objects only. Different media
// boxes let the test identify pages after grafting, reversing and repeating.
func blankPDF(sizes ...image.Point) []byte {
	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n")
	var offsets []int
	object := func(body string) {
		offsets = append(offsets, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", len(offsets), body)
	}
	object("<< /Type /Catalog /Pages 2 0 R >>")
	var kids strings.Builder
	for i := range sizes {
		fmt.Fprintf(&kids, "%d 0 R ", i+3)
	}
	object(fmt.Sprintf("<< /Type /Pages /Count %d /Kids [%s] >>", len(sizes), kids.String()))
	for _, p := range sizes {
		object(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %d %d] /Resources << >> >>", p.X, p.Y))
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, n := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", n)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xref)
	return out.Bytes()
}

func readPDFPictures(t *testing.T, f *FolderService, name string) []image.Point {
	t.Helper()
	b, e := f.desktop.ReadFile(name)
	if e != nil {
		t.Fatal(e)
	}
	z, e := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if e != nil {
		t.Fatal(e)
	}
	var out []image.Point
	for i, item := range z.File {
		if item.Name != fmt.Sprintf("%02d.png", i+1) {
			t.Fatal(item.Name)
		}
		in, e := item.Open()
		if e != nil {
			t.Fatal(e)
		}
		data, e := io.ReadAll(in)
		in.Close()
		if e != nil {
			t.Fatal(e)
		}
		im, e := png.Decode(bytes.NewReader(data))
		if e != nil {
			t.Fatal(e)
		}
		out = append(out, im.Bounds().Size())
	}
	return out
}

func TestPDFImageStaging(t *testing.T) {
	f := newTestFolder(t, 32<<20)
	w, e := f.workspace()
	if e != nil {
		t.Fatal(e)
	}
	defer w.close()
	page := func(name string, width int) {
		var b bytes.Buffer
		if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, width, 5))); err != nil {
			t.Fatal(err)
		}
		if err := w.root.WriteFile(name, b.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
	}
	page("01.png", 2048)
	page("02.png", 2049)
	id := strings.Repeat("a", 26)
	for _, c := range []int{0, 21, 2} {
		if _, e = w.packagePDFImages(t.Context(), id, c); e == nil {
			t.Fatal("accepted", c)
		}
	}
	parts, e := fs.ReadDir(f.desktop.FS(), "成果")
	if e != nil || len(parts) != 0 {
		t.Fatal("failed package leaked results", parts, e)
	}
	page("02.png", 17)
	for _, publish := range []bool{false, true} {
		r, e := w.packagePDFImages(t.Context(), id, 2)
		if e != nil || r.Output == nil {
			t.Fatal(r, e)
		}
		if _, e = f.desktop.Stat(r.Output.Path); !os.IsNotExist(e) {
			t.Fatal("published early", e)
		}
		if e = r.Finish(publish); e != nil {
			t.Fatal(e)
		}
		if publish {
			got := readPDFPictures(t, f, r.Output.Path)
			if !reflect.DeepEqual(got, []image.Point{{X: 2048, Y: 5}, {X: 17, Y: 5}}) {
				t.Fatal(got)
			}
		}
	}
}

func TestPDFRejectInvalidFilesAndPages(t *testing.T) {
	f := newTestFolder(t, 1<<20)
	if e := f.desktop.WriteFile("素材/not.pdf", []byte("not a document"), 0600); e != nil {
		t.Fatal(e)
	}
	cases := []station.TaskRequest{
		{Task: "PDF拆分", Args: []string{"素材/not.pdf", "1,2;print(1)"}},
		{Task: "PDF拆分", Args: []string{"../outside.pdf", "1"}},
		{Task: "PDF转图片", Args: []string{"素材/not.pdf", "1-21"}},
		{Task: "PDF合并", Args: []string{"素材/not.pdf"}},
		{Task: "PDF拆分", Args: []string{"素材/not.pdf", "1"}},
	}
	for i, q := range cases {
		w, e := f.workspace()
		if e != nil {
			t.Fatal(e)
		}
		_, err := w.pdfTask(t.Context(), strings.Repeat("a", 26), q)
		w.close()
		if err == nil || i == len(cases)-1 && err != errPDFFile {
			t.Fatal(q, err)
		}
	}
}

// The source-only suite checks the input form and ZIP handling without
// external binaries. The optional verified-tool run below also exercises
// both fixed programs and the final output content.
func TestPDFSnapshotAndOrder(t *testing.T) {
	f := newTestFolder(t, 128<<20)
	write := func(path string, data []byte) {
		if e := f.desktop.WriteFile(path, data, 0600); e != nil {
			t.Fatal(e)
		}
	}
	src := "素材/第一页.PDF"
	other := "素材/宽页.pdf"
	write(src, blankPDF(image.Pt(100, 150), image.Pt(64, 80)))
	write(other, blankPDF(image.Pt(3000, 1500)))
	w, e := f.workspace()
	if e != nil {
		t.Fatal(e)
	}
	if _, e = w.copyIn(t.Context(), src, "input1.pdf", pdfFileLimit); e != nil {
		t.Fatal(e)
	}
	if e = w.checkPDF("input1.pdf"); e != nil {
		t.Fatal(e)
	}
	w.close()
	tools := os.Getenv("WSCOMPUTE_PDF_TEST_TOOLS")
	if tools == "" {
		return
	}
	if e = f.UseWindowsTools(tools); e != nil {
		t.Fatal(e)
	}
	n := 0
	run := func(want error, task string, args ...string) string {
		t.Helper()
		n++
		w, e := f.workspace()
		if e != nil {
			t.Fatal(e)
		}
		defer w.close()
		id := strings.Repeat(string(rune('a'+n)), 26)
		r, e := w.pdfTask(context.Background(), id, station.TaskRequest{Task: task, Args: args})
		if e != want {
			t.Fatalf("%s %v: %v want %v", task, args, e, want)
		}
		if want != nil {
			return ""
		}
		if r.Output == nil || r.Output.Bytes <= 0 {
			t.Fatal(r)
		}
		if e = r.Finish(true); e != nil {
			t.Fatal(e)
		}
		t.Log(task, r.Output.Path, r.Output.Bytes)
		return r.Output.Path
	}
	merged := run(nil, "PDF合并", src, other)
	split := run(nil, "PDF拆分", merged, "3-2,1,2")
	verify := func(name string, want ...image.Point) {
		t.Helper()
		got := readPDFPictures(t, f, name)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s %v want %v", name, got, want)
		}
	}
	a, b, c := image.Pt(200, 300), image.Pt(128, 160), image.Pt(2048, 1024)
	verify(run(nil, "PDF转图片", split), c, b, a, b)
	verify(run(nil, "PDF转图片", merged, "2-1,3,1"), b, a, c, a)
	run(errPDFPage, "PDF转图片", src, "2,3")
	run(errPDFPage, "PDF拆分", src, "3")
	pages := make([]image.Point, 21)
	for i := range pages {
		pages[i] = image.Pt(7, 6)
	}
	write("素材/21.pdf", blankPDF(pages...))
	run(errPDFPageLimit, "PDF转图片", "素材/21.pdf")
	verify(run(nil, "PDF转图片", "素材/21.pdf", "21"), image.Pt(14, 12))
}
