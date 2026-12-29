package vmagent

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"html"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
	"wscompute/station"
)

const markdownLimit = 16 << 20
const documentLimit = 256 << 20

// Only these fixed programs are placed in the private workspace. Input
// Markdown is never interpolated into a template, filter, command or path.
const plainReferences = "function Image(el) return el.caption end\n" +
	"function Link(el) return el.content end\n" +
	"function RawInline(el) return {} end\n" +
	"function RawBlock(el) return {} end\n" +
	"function Meta(m) return {} end\n"

const renderDocument = "var doc = Document.openDocument('input.html');\n" +
	"doc.layout(595, 842, 11);\n" +
	"var pages = doc.countPages();\n" +
	"if (pages < 1 || pages > 4096) throw new Error('page limit');\n" +
	"var out = new DocumentWriter('layout.pdf', 'pdf', '');\n" +
	"for (var i = 0; i < pages; i++) {\n" +
	"  var page = doc.loadPage(i);\n" +
	"  page.run(out.beginPage(page.getBounds()), Matrix.identity);\n" +
	"  out.endPage();\n" +
	"}\n" +
	"out.close();\n" +
	"var pdf = new PDFDocument('layout.pdf');\n" +
	"try { pdf.subsetFonts(); } catch (e) {}\n" +
	"pdf.save('output.pdf', 'garbage=compact,compress');\n"

var errDocument = fileFailure("format", "文档格式或转换结果无效")
var errMarkdown = fileFailure("format", "请输入 16 MiB 以内的 UTF-8 Markdown 文档")

// The deployment records two independent digests. Recheck both on demand
// without starting the database or attempting package resolution.
func (w *taskDir) verifyDuckDB(ctx context.Context) error {
	tool, e := w.tools.checked("duckdb.exe")
	if e != nil {
		return e
	}
	pin := tool.pin
	root, e := os.OpenRoot(filepath.Dir(filepath.Dir(tool.file)))
	if e != nil {
		return errToolChanged
	}
	defer root.Close()
	for _, archive := range []bool{true, false} {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		name := filepath.Join(filepath.Base(filepath.Dir(tool.file)), pin.File)
		if archive {
			name = filepath.Join("packages", pin.ID+".bin")
		}
		fd, st, e := openCopySource(root, name)
		if e != nil {
			return errToolChanged
		}
		valid := pin.Verify(fd, archive)
		if checkedClose(fd, st) != nil || !valid {
			return errToolChanged
		}
	}
	return ctx.Err()
}

func (w *taskDir) documentTask(ctx context.Context, id string, q station.TaskRequest) (out station.TaskResult, err error) {
	if _, e, known := q.ExternalArguments(); e != nil || !known {
		return out, errFolderRequest
	}
	switch q.Task {
	case "工具自检":
		return out, w.verifyDuckDB(ctx)
	case "文档转Word", "文档转PDF":
	default:
		return out, errFolderRequest
	}
	raw, e := w.readSmall(ctx, q.Args[0], markdownLimit)
	if e != nil {
		return out, e
	}
	raw = bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
	if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		return out, errMarkdown
	}
	if e = w.root.Mkdir("pandoc-data", 0700); e != nil {
		return out, e
	}
	if e = w.root.WriteFile("input.md", raw, 0600); e != nil {
		return out, e
	}
	if e = w.root.WriteFile("noimage.lua", []byte(plainReferences), 0600); e != nil {
		return out, e
	}
	pdf := q.Task == "文档转PDF"
	ext := ".docx"
	args := []string{"--sandbox", "--data-dir=pandoc-data", "--lua-filter=noimage.lua", "-f"}
	if pdf {
		ext = ".pdf"
		if e = w.root.WriteFile("layout.html", []byte("$body$\n"), 0600); e != nil {
			return out, e
		}
		args = append(args, "markdown_strict-raw_html+pipe_tables+backtick_code_blocks+fenced_code_blocks+strikeout", "-t", "html5", "--template=layout.html", "--wrap=none", "-o", "body.html", "input.md")
	} else {
		args = append(args, "markdown-raw_attribute-raw_html-raw_tex-yaml_metadata_block", "-t", "docx", "-o", "output.docx", "input.md")
	}
	if _, _, e = w.execute(ctx, "pandoc.exe", args, nil, 10*time.Minute); e != nil {
		return out, e
	}
	if pdf {
		if e = w.toPDF(ctx); e != nil {
			return out, e
		}
	}
	dest := "output" + ext
	if e = w.checkDocument(dest, pdf); e != nil {
		return out, e
	}
	return w.publish(ctx, dest, "成果/doc-"+id+ext, documentLimit)
}

func (w *taskDir) checkDocument(name string, pdf bool) error {
	fd, st, e := openCopySource(w.root, name)
	if e != nil {
		return e
	}
	defer fd.Close()
	if st.Size() > documentLimit {
		return errTooLarge
	}
	if pdf {
		var prefix [5]byte
		if _, e := io.ReadFull(fd, prefix[:]); e != nil || string(prefix[:]) != "%PDF-" {
			return errDocument
		}
		return nil
	}
	z, e := zip.NewReader(fd, st.Size())
	if e != nil {
		return errDocument
	}
	found := false
	for _, member := range z.File {
		if member.Name == "word/document.xml" && member.UncompressedSize64 > 0 {
			found = true
		}
		if strings.HasPrefix(member.Name, "word/media/") || strings.HasPrefix(member.Name, "word/embeddings/") {
			return errDocument
		}
	}
	if !found {
		return errDocument
	}
	return nil
}

func (w *taskDir) toPDF(ctx context.Context) error {
	fd, st, e := openCopySource(w.root, "body.html")
	if e != nil {
		return e
	}
	defer fd.Close()
	if st.Size() > 64<<20 {
		return errTooLarge
	}
	htmlBytes, e := printableBody(ctx, fd)
	if e != nil {
		return e
	}
	if e = w.root.WriteFile("input.html", htmlBytes, 0600); e != nil {
		return e
	}
	if e = w.root.WriteFile("render.js", []byte(renderDocument), 0600); e != nil {
		return e
	}
	_, _, e = w.execute(ctx, "mutool.exe", []string{"run", "render.js"}, nil, 10*time.Minute)
	return e
}

// Rebuild only plain layout tags and escaped text. No style, URI, file
// reference, event attribute or active element can reach the renderer.
func printableBody(ctx context.Context, input io.Reader) ([]byte, error) {
	var b bytes.Buffer
	b.WriteString("<html><head><meta charset=\"utf-8\"></head><body>\n")
	d := xml.NewDecoder(input)
	d.Strict = false
	d.AutoClose = xml.HTMLAutoClose
	d.Entity = xml.HTMLEntity
	depth := 0
	for {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		tok, e := d.Token()
		if e == io.EOF {
			break
		}
		if e != nil {
			return nil, errDocument
		}
		switch v := tok.(type) {
		case xml.StartElement:
			depth++
			if depth > 128 {
				return nil, errDocument
			}
			if layoutTag(v.Name.Local) {
				b.WriteString("<" + v.Name.Local + ">")
			}
		case xml.EndElement:
			depth--
			if layoutTag(v.Name.Local) && v.Name.Local != "br" && v.Name.Local != "hr" {
				b.WriteString("</" + v.Name.Local + ">")
			}
		case xml.CharData:
			b.WriteString(html.EscapeString(string(v)))
		}
		if b.Len() > 64<<20 {
			return nil, errTooLarge
		}
	}
	b.WriteString("</body></html>")
	return b.Bytes(), nil
}
func layoutTag(t string) bool {
	switch t {
	case "p", "span", "em", "strong", "b", "i", "u", "sub", "sup", "s", "del", "blockquote", "code", "pre", "div", "br", "hr",
		"h1", "h2", "h3", "h4", "h5", "h6", "ol", "ul", "li", "dl", "dt", "dd", "table", "thead", "tbody", "tfoot", "th", "td", "tr", "caption", "section":
		return true
	}
	return false
}
