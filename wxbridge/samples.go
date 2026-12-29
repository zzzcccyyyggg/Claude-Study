package wxbridge

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strings"
	"sync"
	"time"
)

// TextSample is inert test content. None of these strings is interpreted.
type TextSample struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

func sampleFilter(only string) func(string) bool {
	ids := make(map[string]bool)
	for id := range strings.SplitSeq(only, ",") {
		ids[strings.ToUpper(strings.TrimSpace(id))] = true
	}
	return func(id string) bool { return only == "" || ids[id] }
}

// TextSamples preserves catalog order and omits unknown IDs.
func TextSamples(only string) []TextSample {
	items := []TextSample{
		{"T01", "T01 小雨过后云开了。"},
		{"T02", "T02 White clouds above the city."},
		{"T03", "T03 会议室 A-12，温度 21.5°C"},
		{"T04", "T04 /samples/demo_01/read-me.txt"},
		{"T05", `T05 inspect "离线 样本" --view 'summary'`},
		{"T06", "T06 demo <left> | <right> && !?"},
		{"T07", "T07 第一段\nSecond line\n末行 123"},
		{"T08", "T08 if ok:\n    value = 2 + 3"},
		{"T09", "T09 https://example.invalid/art?view=A&n=4#row"},
		{"T10", `T10 %&*#$^~{}[]/|\=+-_`},
		{"T11", "T11 O0 / 1Il | rn m / cl d"},
		{"T12", "T12 「文字」：今天（周三），开会——对吗？"},
	}
	keep := sampleFilter(only)
	out := make([]TextSample, 0, len(items))
	for _, s := range items {
		if keep(s.ID) {
			out = append(out, s)
		}
	}
	return out
}

type FileSample struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Size   int    `json:"size"`
	SHA256 string `json:"sha256"`
	Dims   []int  `json:"dims,omitempty"`
	Data   []byte `json:"-"`
}

type fixture struct {
	id, name      string
	width, height int
	get           func() ([]byte, error)
}

var fixtures = []fixture{
	{"I1", "IMG-I1.png", 800, 600, sync.OnceValues(func() ([]byte, error) { return samplePNG(800, 600, 1) })},
	{"I2", "IMG-I2.png", 2400, 1800, sync.OnceValues(func() ([]byte, error) { return samplePNG(2400, 1800, 2) })},
	{"F1", "测试文件-F1.txt", 0, 0, sync.OnceValues(func() ([]byte, error) {
		return []byte(strings.Repeat("F1 文件校验用的示例文本。\nMixed text 123 ABC abc\n保留换行、全角符号与 English punctuation!\n", 20)), nil
	})},
	{"F2", "report-F2.pdf", 0, 0, sync.OnceValues(samplePDF)},
	{"F3", "表格-F3.docx", 0, 0, sync.OnceValues(func() ([]byte, error) { return sampleArchive(true) })},
	{"F4", "data-F4.zip", 0, 0, sync.OnceValues(func() ([]byte, error) { return sampleArchive(false) })},
}

func sampleHash(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

// FileSamples returns new byte slices, never host paths or shared mutable data.
func FileSamples(only string) ([]FileSample, error) {
	keep := sampleFilter(only)
	out := make([]FileSample, 0, len(fixtures))
	for _, f := range fixtures {
		if !keep(f.id) {
			continue
		}
		data, err := f.get()
		if err != nil {
			return nil, err
		}
		s := FileSample{ID: f.id, Name: f.name, Size: len(data), SHA256: sampleHash(data), Kind: "file", Data: bytes.Clone(data)}
		if f.width > 0 {
			s.Kind = "image"
			s.Dims = []int{f.width, f.height}
		}
		out = append(out, s)
	}
	return out, nil
}

func samplePNG(w, h, id int) ([]byte, error) {
	im := image.NewRGBA(image.Rect(0, 0, w, h))
	fill := func(r image.Rectangle, c color.Color) { draw.Draw(im, r, image.NewUniform(c), image.Point{}, draw.Src) }
	fill(im.Bounds(), color.Gray{Y: 245})
	for x := 0; x < w; x += 40 {
		red := uint8(x * 255 / w)
		fill(image.Rect(x, 0, x+20, h), color.RGBA{R: red, G: 120, B: 255 - red, A: 255})
	}
	for y := 0; y < h; y += 60 {
		fill(image.Rect(0, y, w, y+2), color.Black)
	}
	panel := image.Rect(w/4, h/4, 3*w/4, 3*h/4)
	fill(panel, color.Black)
	fill(panel.Inset(4), color.White)
	// Centered I1/I2 markers, independent of installed fonts.
	digits := [...]string{"111010010010111", "010110010010111", "111001111100111"}
	unit := w / 32
	for k, n := range []int{0, id} {
		for i, v := range digits[n] {
			if v != '1' {
				continue
			}
			x := w/2 - 4*unit + (5*k+i%3)*unit
			y := h/2 - 5*unit/2 + i/3*unit
			fill(image.Rect(x, y, x+unit, y+unit), color.Black)
		}
	}
	var buf bytes.Buffer
	err := png.Encode(&buf, im)
	return buf.Bytes(), err
}

func samplePDF() ([]byte, error) {
	const content = "BT /A 15 Tf 30 78 Td (File test F2 - offline) Tj ET\n"
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 300 144] /Resources << /Font << /A 4 0 R >> >> /Contents 5 0 R >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(content), content),
	}
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	var offsets []int
	for i, obj := range objects {
		offsets = append(offsets, buf.Len())
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	pos := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, pos)
	return buf.Bytes(), nil
}

func sampleArchive(word bool) ([]byte, error) {
	entries := [][2]string{{"inside-F4.txt", strings.Repeat("F4 offline archive test\n", 10)}}
	if word {
		entries = [][2]string{
			{"[Content_Types].xml", `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`},
			{"_rels/.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`},
			{"word/document.xml", `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>F3 离线文档校验</w:t></w:r></w:p></w:body></w:document>`},
		}
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, e := range entries {
		w, err := z.CreateHeader(&zip.FileHeader{Name: e[0], Method: zip.Deflate, Modified: time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC)})
		if err != nil {
			return nil, err
		}
		if _, err = w.Write([]byte(e[1])); err != nil {
			return nil, err
		}
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
