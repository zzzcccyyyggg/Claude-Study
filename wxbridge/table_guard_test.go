package wxbridge

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"hash/crc32"
	"strings"
	"testing"
	"time"

	"wscompute/xfer"
)

// Central-directory metadata suffices. Never read any member payload.
func guardSheet(t *testing.T, raw string, extra []byte, flagUTF8 bool) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, entry := range []*zip.FileHeader{
		{Name: "[Content_Types].xml"},
		{Name: raw, NonUTF8: true, Extra: extra},
	} {
		if _, err := z.CreateHeader(entry); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	b := buf.Bytes()
	if flagUTF8 {
		i := bytes.LastIndex(b, []byte("PK\x01\x02"))
		if i < 0 {
			t.Fatal("central directory")
		}
		b[i+9] |= 8
	}
	return b
}

func TestTableGuardCentralDirectory(t *testing.T) {
	const raw = "xl/报表.xml"
	path := func(key, replacement string) []byte {
		p := make([]byte, 9)
		binary.LittleEndian.PutUint16(p, 0x7075)
		binary.LittleEndian.PutUint16(p[2:], uint16(5+len(replacement)))
		p[4] = 1
		binary.LittleEndian.PutUint32(p[5:], crc32.ChecksumIEEE([]byte(key)))
		return append(p, replacement...)
	}
	for _, tc := range []struct {
		label, name string
		extra       []byte
		flag        bool
		kind        string
	}{
		{"valid", raw, nil, true, "xlsx"},
		{"legacy-name", "xl/\x82.xml", nil, false, "xlsx"},
		{"bad-name", "xl/\x82.xml", nil, true, ""},
		{"bad-extra", raw, []byte{0x1, 0x2, 0x4, 0x0, 0x1}, true, ""},
		{"bad-path", raw, []byte{0x75, 0x70, 0x1, 0x0, 0x1}, true, ""},
		{"bad-spelling", raw, path(raw, "xl/\xff.xml"), true, ""},
		{"ignore-stale", raw, path("old", "word/\xff.xml"), true, "xlsx"},
		{"empty-keeps-name", raw, path(raw, ""), true, "xlsx"},
		{"unicode-replaces", raw, path(raw, "word/文档.xml"), true, "docx"},
		{"unicode-prefix", "legacy.dat", path("legacy.dat", raw), false, "xlsx"},
		{"unicode-no-prefix", raw, path(raw, "普通.xml"), true, "zip"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			data := guardSheet(t, tc.name, tc.extra, tc.flag)
			if v := inboundType(data); v != tc.kind {
				t.Fatalf("detected %q", v)
			}
			for _, ext := range []string{"xlsx", "docx", "zip"} {
				f := Attachment{Name: "资料." + ext, Data: data}
				in, out := CheckInbound(epoch, 1, f), CheckOutbound(f)
				o := NewOutbound(true)
				got := o.CheckDirectory(epoch, "主控", "get", f, false)
				if ext == tc.kind {
					if in.Type != ext || out.Type != ext || !out.NeedsConfirm || got.Status != "queued" || got.ID == "" {
						t.Fatal(in, out, got)
					}
					continue
				}
				why := "name-ext-mismatch"
				if tc.kind == "" {
					why = "type"
				}
				if in.Reason != why || out.Reason != why || got.Reason != why || got.Status != "held" || got.ID != "" || len(o.NativeGot("主控")) != 0 || ValidateNativeMedia(f, "file") {
					t.Fatal(in, out, got)
				}
			}
		})
	}
}

type tableGuardIntake struct {
	client *xfer.Client
	calls  int
}

func (s *tableGuardIntake) Configured() bool          { return true }
func (s *tableGuardIntake) WaitForFile(int) time.Time { return epoch }
func (s *tableGuardIntake) PutInbound(peer string, file Attachment) string {
	s.calls++
	if peer != "主控" {
		return "unavailable"
	}
	if _, err := s.client.Put(context.Background(), file.Name, file.Data); err != nil {
		return err.Error()
	}
	return ""
}

func TestTableGuardTransfer(t *testing.T) {
	book := guardSheet(t, "xl/workbook.xml", nil, true)
	for _, tc := range []struct {
		name               string
		data               []byte
		normalized, reason string
		confirm            bool
	}{
		{"微信清单.CSV", []byte("\xd6\xd0\xce\xc4,12\n"), "清单.csv", "", false},
		{"清单.JSON", []byte("not structured"), "清单.json", "", false},
		{"清单.XLSX", book, "清单.xlsx", "", true},
		{"清单.XLSM", book, "", "name-ext-mismatch", false},
		{"清单.xls", []byte("\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1\x00"), "", "type", false},
		{"清单.parquet", []byte("PAR1\x00PAR1"), "", "type", false},
		{"清单.parquet", []byte("label,value"), "", "name-ext-mismatch", false},
		{"清单.csv", []byte("a\x00b"), "", "type", false},
		{"清单.jsonl", []byte("{}\n"), "", "name-ext-mismatch", false},
		{"清单.xlsx", guardSheet(t, "xl/\xff.xml", nil, true), "", "type", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := testBridge(t)
			store := xfer.NewServer(func() time.Time { return epoch })
			sink := &tableGuardIntake{client: store.Client(func() error { return nil })}
			b.SetIntake(sink)
			e := direct("")
			f := Attachment{Name: tc.name, Data: tc.data}
			e.Attachment = &f
			r := b.Handle(epoch, e)
			inspect := CheckOutbound(f)
			// Workspace-side storage is format agnostic. Check the returned
			// bytes, including formats for which no intake attempt is made.
			if err := store.Publish(f.Name, f.Data); err != nil {
				t.Fatal(err)
			}
			data, err := sink.client.Get(t.Context(), f.Name)
			if err != nil || !bytes.Equal(data, f.Data) {
				t.Fatal("workspace transfer", err)
			}
			o := NewOutbound(true)
			out := o.CheckDirectory(epoch, "主控", "auto", Attachment{f.Name, data}, false)
			if tc.reason != "" {
				if r.Reason != tc.reason || sink.calls != 0 || len(b.Flush(epoch, true)) != 0 || inspect.Reason != tc.reason || out.Status != "held" || out.Reason != tc.reason || out.ID != "" {
					t.Fatal(r, inspect, out)
				}
				return
			}
			body, err := store.Input(tc.normalized)
			if err != nil || !bytes.Equal(body, f.Data) || r.Action != "buffer" || sink.calls != 1 || r.Inbound.Name != tc.normalized || inspect.NeedsConfirm != tc.confirm {
				t.Fatal(err, r, inspect)
			}
			if tc.confirm {
				if out.Status != "offered" || out.Reason != "confirmation" || out.ID != "" || len(o.NativeGot("主控")) != 0 {
					t.Fatal(out)
				}
				out = o.CheckDirectory(epoch, "主控", "get", f, false)
			}
			if _, ok := o.Take(epoch, "其他", out.ID); ok {
				t.Fatal("foreign peer")
			}
			got, ok := o.Take(epoch, "主控", out.ID)
			if out.Status != "queued" || !ok || got.Name != tc.name || !bytes.Equal(got.Data, tc.data) {
				t.Fatal(out)
			}
			if _, ok := o.Take(epoch, "主控", out.ID); ok {
				t.Fatal("duplicate")
			}
		})
	}
}

func TestTableGuardOutboundDetails(t *testing.T) {
	for _, name := range []string{".ENV.local", ".netrc.csv", ".NPMRC.json", ".pgpass.txt", "ID_1.csv", "test.KEY", "demoCredential.xlsx"} {
		if !heldName(name) || CheckOutbound(Attachment{Name: name}).Reason != "name" {
			t.Fatal(name)
		}
	}
	f := Attachment{Name: "记录.csv", Data: []byte("密码=示例文档")}
	if d := CheckOutbound(f); d.Reason != "secret" || len(d.Findings) == 0 || d.Ext != "" {
		t.Fatal(d)
	}
	f = Attachment{Name: "动画.GIF", Data: []byte("GIF89a")}
	if d := CheckOutbound(f); d.Ext != "gif" || d.Kind != "image" || d.Type != "gif" || d.NeedsConfirm || NewOutbound(true).Check(epoch, "主控", "get", f).Media != "file" {
		t.Fatal(d)
	}
	f = Attachment{Name: "数据.csv", Data: make([]byte, (20<<20)+1)}
	if d := CheckOutbound(f); d.Reason != "type" || RedactAttachment(f).Reason != "too-big" {
		t.Fatal(d)
	}
	f.Data = []byte(strings.Repeat("x", (20<<20)+1))
	if d := CheckOutbound(f); d.Reason != "too-big" {
		t.Fatal(d)
	}
}
