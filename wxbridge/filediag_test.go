package wxbridge

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"slices"
	"strings"
	"testing"
)

func TestFileDiagLoopback(t *testing.T) {
	r, err := DiagnoseFiles(FileDiagRequest{Loopback: true})
	if err != nil || r.Sent != 6 || r.Verified != 0 || r.Received != 6 || len(r.Missing) != 0 {
		t.Fatal(r, err)
	}
	for _, row := range r.Rows {
		if !row.Sent || !row.Exact || !row.Received || row.Data != nil || row.Method != map[string]string{"image": "copy-image", "file": "copy-uri"}[row.Kind] {
			t.Fatal(row)
		}
	}
	r, err = DiagnoseFiles(FileDiagRequest{Only: " I1,f3,F1,F2", Loopback: true, PhoneChecked: true, PhoneProblems: "i1，F1、 f3"})
	if err != nil || r.Verified != 1 || !r.Rows[2].Verified {
		t.Fatal(r, err)
	}
}

func TestFileDiagSendAndDisclosure(t *testing.T) {
	sample, _ := FileSamples("F1")
	bad := []byte("unrelated secret")
	r, err := DiagnoseFiles(FileDiagRequest{Only: "I1,I2,F1,F2", PhoneChecked: true, Cases: []FileDiagCase{
		{ID: "I1", Changed: true, DialogPasted: true},
		{ID: "I2", Changed: true, DialogPasted: true},
		{ID: "F1", Pasted: []bool{false, true}, Changed: true, Targets: []FileTarget{{Format: "text/plain", Data: sample[0].Data}}, Bubble: []string{"测试文件-f1", "22.3 KB", "已下载", "private fragment"}, Menu: []string{"复制", "CopY", "Save As…", "private fragment"}},
		{ID: "F2", Pasted: []bool{true, true}, Targets: []FileTarget{{Format: "application/pdf", Data: bad}}},
	}})
	if err != nil || r.Sent != 2 || r.Verified != 2 || r.Received != 0 || r.Rows[0].SendMethod != "dialog" || r.Rows[1].Pasted || !r.Rows[3].Pasted || r.Rows[3].Sent || len(r.Rows[3].Attempts) != 1 {
		t.Fatal(r, err)
	}
	f := r.Rows[2]
	if f.SendMethod != "clip-gnome-copied-files" || !f.Bubble.StemSeen || !f.Bubble.SizeText || !slices.Equal(f.MenuWords, []string{"复制", "另存为"}) || !slices.Equal(f.Bubble.StatusWords, []string{"已下载"}) {
		t.Fatal(f)
	}
	raw, _ := json.Marshal(r)
	if bytes.Contains(raw, []byte("private")) || bytes.Contains(raw, []byte("unrelated")) {
		t.Fatal("diagnosis leaked payload")
	}
}

func TestFileDiagCopyAndVirtualURI(t *testing.T) {
	sample, _ := FileSamples("F1")
	s := sample[0]
	for _, method := range []string{"clip-text/uri-list", "clip-gnome-copied-files"} {
		target, err := FileSampleTarget(s, method)
		if err != nil || !bytes.Contains(target.Data, []byte("%E6")) {
			t.Fatal(err)
		}
		for _, v := range []struct {
			body  string
			files []Attachment
			want  string
		}{
			{string(target.Data), target.Files, "copy-uri"},
			{string(target.Data), nil, ""},
			{string(target.Data), []Attachment{{Name: s.Name, Data: []byte("bad")}}, ""},
			{strings.Replace(string(target.Data), "///", "//outside/", 1), target.Files, ""},
			{strings.Replace(string(target.Data), "/samples/", "/samples/%2E%2E%2F", 1), target.Files, ""},
			{strings.Repeat("file:///samples/unknown\n", 3) + string(target.Data), target.Files, ""},
		} {
			q := FileDiagRequest{Only: s.ID, Cases: []FileDiagCase{{ID: s.ID, Targets: []FileTarget{{Format: target.Format, Data: []byte(v.body), Files: v.files}}}}}
			out, err := DiagnoseFiles(q)
			if err != nil || out.Rows[0].Method != v.want || out.Rows[0].Received != (v.want != "") {
				t.Fatal(v.body, err, out)
			}
		}
	}
	q := FileDiagRequest{Only: s.ID, Cases: []FileDiagCase{{ID: s.ID, Targets: []FileTarget{{Format: "application/octet-stream", Data: s.Data}}}}}
	out, err := DiagnoseFiles(q)
	if err != nil || out.Rows[0].Method != "copy-bytes" {
		t.Fatal(out, err)
	}
}

func TestFileDiagImageOrder(t *testing.T) {
	sample, _ := FileSamples("I1")
	for _, w := range []int{400, 800} {
		var encoded bytes.Buffer
		if err := png.Encode(&encoded, image.NewGray(image.Rect(0, 0, w, 600))); err != nil {
			t.Fatal(err)
		}
		c := FileDiagCase{ID: "I1", Targets: []FileTarget{{Format: "image/png", Data: []byte("invalid")}, {Format: "image/png", Data: encoded.Bytes()}, {Format: "image/png", Data: sample[0].Data}}, Saved: sample[0].Data, Downloaded: sample[0].Data}
		r, err := DiagnoseFiles(FileDiagRequest{Only: c.ID, Cases: []FileDiagCase{c}})
		if err != nil || r.Rows[0].Exact || r.Rows[0].Received != (w == 800) || !r.Rows[0].Downloaded || !r.Rows[0].SavedExact {
			t.Fatal(w, r, err)
		}
		c.Saved = encoded.Bytes()
		c.Targets = nil
		c.Downloaded = nil
		r, err = DiagnoseFiles(FileDiagRequest{Only: c.ID, Cases: []FileDiagCase{c}})
		if err != nil || r.Rows[0].SavedDimsKept != (w == 800) || r.Rows[0].Received != (w == 800) {
			t.Fatal(r, err)
		}
	}
}

func TestFileDiagSnapshots(t *testing.T) {
	sample, _ := FileSamples("F1")
	s := sample[0]
	key := "xwechat_files/hidden/2026-12/0123456789abcdef/file/test.txt"
	q := FileDiagRequest{Only: "F1", Before: []FileSnapshot{{Key: key, Size: s.Size, Modified: 2}, {Key: "removed", Size: 22}},
		After: []FileSnapshot{{Key: key, Modified: 2, Data: s.Data}, {Key: "downloads/file.zip", Size: 20}}}
	r, err := DiagnoseFiles(q)
	if err != nil || r.NewFileCount != 1 || r.Received != 0 {
		t.Fatal(r, err)
	}
	q.After[0].Modified++
	r, err = DiagnoseFiles(q)
	if err != nil || r.NewFileCount != 2 || r.NewBytes != s.Size+20 || r.Received != 1 || r.NewFiles[0].Category != "xwechat_files/<id>/YYYY-MM/<hex>/file/*.txt" {
		t.Fatal(r, err)
	}
	for _, bad := range []FileDiagRequest{
		{Loopback: true, Cases: []FileDiagCase{{ID: "F1"}}},
		{Only: "F1", Cases: []FileDiagCase{{ID: "F1"}, {ID: "F1"}}},
		{Only: "F1", Cases: []FileDiagCase{{ID: "I1"}}},
		{After: []FileSnapshot{{Key: "../file"}}},
		{After: []FileSnapshot{{Key: "ok", Size: 2, Data: []byte("xxx")}}},
	} {
		if _, err := DiagnoseFiles(bad); err == nil {
			t.Fatal("accepted invalid case")
		}
	}
}
