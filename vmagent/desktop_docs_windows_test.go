//go:build windows && amd64 && stationtools

package vmagent

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"os"
	"strings"
	"testing"
	"time"
	"wscompute/station"
)

func TestWindowsDocumentTools(t *testing.T) {
	dir := os.Getenv("WSCOMPUTE_DOC_TOOLS")
	f := newTestFolder(t, 256<<20)
	if e := f.UseWindowsTools(dir); e != nil {
		t.Fatal(e)
	}
	raw := "# 算力站文档\n\n核对正文 123 ![图片说明](absent.png) [链接文字](about:blank)\n\n| 字段 | 数量 |\n|---|---|\n| 测试 | 2 |\n\n示例\n\n```text\nplain text\n```\n"
	if e := f.desktop.WriteFile("素材/说明.md", []byte(raw), 0600); e != nil {
		t.Fatal(e)
	}
	for _, task := range []string{"工具自检", "文档转Word", "文档转PDF"} {
		t.Run(task, func(t *testing.T) {
			w, e := f.workspace()
			if e != nil {
				t.Fatal(e)
			}
			defer w.close()
			q := station.TaskRequest{Task: task}
			if task != "工具自检" {
				q.Args = []string{"素材/说明.md"}
			}
			r, e := w.documentTask(t.Context(), "abcdefghijklmnopqrstuvwx23", q)
			if e != nil {
				t.Fatal(e)
			}
			defer r.Finish(false)
			if task == "工具自检" {
				if r.Output != nil {
					t.Fatal(r.Output)
				}
				return
			}
			if r.Output == nil || r.Output.Bytes < 100 {
				t.Fatal(r)
			}
			t.Log(r.Output.Path, r.Output.Bytes)
			if _, e := f.desktop.Stat(r.Output.Path); !os.IsNotExist(e) {
				t.Fatal("visible before commit")
			}
			if e = r.Finish(true); e != nil {
				t.Fatal(e)
			}
			if _, e := f.desktop.Stat(r.Output.Path); e != nil {
				t.Fatal(e)
			}
			if task == "文档转PDF" {
				out, _, e := w.execute(t.Context(), "mutool.exe", []string{"draw", "-F", "txt", "-o", "-", "output.pdf"}, nil, time.Minute)
				if e != nil || !bytes.Contains(out, []byte("123")) || !bytes.Contains(out, []byte("正文")) || !bytes.Contains(out, []byte("图片说明")) {
					t.Fatal(e, string(out))
				}
			} else {
				file, e := w.root.Open("output.docx")
				if e != nil {
					t.Fatal(e)
				}
				defer file.Close()
				z, e := zip.NewReader(file, r.Output.Bytes)
				if e != nil {
					t.Fatal(e)
				}
				documentFile, e := z.Open("word/document.xml")
				if e != nil {
					t.Fatal(e)
				}
				defer documentFile.Close()
				b, e := io.ReadAll(documentFile)
				decoder := xml.NewDecoder(bytes.NewReader(b))
				var text strings.Builder
				for {
					tok, err := decoder.Token()
					if err == io.EOF {
						break
					}
					if err != nil {
						t.Fatal(err)
					}
					if ch, ok := tok.(xml.CharData); ok {
						text.Write(ch)
					}
				}
				if e != nil || !strings.Contains(text.String(), "正文 123") || !strings.Contains(text.String(), "图片说明") || strings.Contains(string(b), "absent.png") {
					t.Fatal(e, text.String())
				}
			}
		})
	}
}
