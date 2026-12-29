package vmagent

import (
	"archive/zip"
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"strings"
	"testing"
	"time"
	"wscompute/station"
)

func waitFixed(t *testing.T, r *taskRow) station.JobInfo {
	t.Helper()
	select {
	case <-r.done:
		return r.info
	case <-time.After(5 * time.Second):
		t.Fatal("task timeout")
		return station.JobInfo{}
	}
}
func TestFixedQueue(t *testing.T) {
	f := newTestFolder(t, -1)
	j := NewFixedJobs(f, 1)
	defer j.Close()
	f.lane <- struct{}{}
	q := station.TaskRequest{Task: "自检"}
	a, e := j.submit(q)
	if e != nil {
		t.Fatal(e)
	}
	b, e := j.submit(q)
	if e != nil {
		t.Fatal(e)
	}
	if len(j.List(true)) != 1 || j.List(false)[0].State != "queued" {
		t.Fatal(j.List(false))
	}
	if x, e := j.action(b.info.ID, true); e != nil || x.State != "cancelled" {
		t.Fatal(x, e)
	}
	if x, e := j.action(a.info.ID, true); e != nil || x.State != "cancelling" {
		t.Fatal(x, e)
	}
	if waitFixed(t, a).State != "cancelled" || waitFixed(t, b).State != "cancelled" {
		t.Fatal("cancel")
	}
	var first string
	for i := 0; i < 64; i++ {
		x, e := j.submit(q)
		if e != nil {
			t.Fatal(e)
		}
		if i == 0 {
			first = x.info.ID
		}
	}
	if _, e := j.submit(q); e == nil {
		t.Fatal("queue overflow")
	}
	if _, e := j.action(b.info.ID, false); e == nil {
		t.Fatal("old history survived")
	}
	if _, e := j.action(first, false); e != nil {
		t.Fatal(e)
	}
	<-f.lane
	j.Close()
	if len(j.List(true)) != 0 {
		t.Fatal("queue not drained")
	}
	if _, e := j.submit(q); e == nil {
		t.Fatal("closed")
	}
}
func TestFixedArchiveLayout(t *testing.T) {
	for _, p := range []string{"../gone", "a//b", "a/b/", "c:/a", "b\\d", "a/COM1.txt", "a/.result-a.tmp", "/b", ".", "a/./b", "a/..", "a/b. "} {
		if (layout{}).add(p, false) == nil {
			t.Error(p)
		}
	}
	for _, pair := range [][2]string{{"a", "a/b"}, {"a/b", "a"}, {"a/b", "a/b"}, {"a/b", "A/B"}, {"a/b", "A/c"}} {
		l := layout{}
		if l.add(pair[0], false) != nil || l.add(pair[1], false) == nil {
			t.Fatal(pair)
		}
	}
	a, e := memberNames([]string{"素材/甲/a", "素材/甲/b/c"})
	if e != nil || a[0] != "a" || a[1] != "b/c" {
		t.Fatal(a, e)
	}
}
func TestFixedPublishAndDiscard(t *testing.T) {
	f := newTestFolder(t, 1<<20)
	ctx := context.Background()
	for _, s := range []string{"素材/a", "素材/b"} {
		if e := f.desktop.WriteFile(s, []byte(s), 0600); e != nil {
			t.Fatal(e)
		}
	}
	q := station.TaskRequest{Task: "ZIP打包", Args: []string{"素材/a", "素材/b"}}
	r, e := f.perform(ctx, "test", q)
	if e != nil {
		t.Fatal(e)
	}
	dest := r.Output.Path
	if _, e = f.desktop.Stat(dest); !os.IsNotExist(e) {
		t.Fatal(e)
	}
	if e = r.Finish(false); e != nil || f.AddedBytes() != 0 {
		t.Fatal(e)
	}
	r, e = f.perform(ctx, "test", q)
	if e != nil || r.Finish(true) != nil {
		t.Fatal(e)
	}
	q = station.TaskRequest{Task: "ZIP解包", Args: []string{dest}}
	for i := range 2 {
		r, e = f.perform(ctx, "unpack", q)
		if e != nil {
			t.Fatal(e)
		}
		if r.Unpacked.Files != 2 {
			t.Fatal(r)
		}
		if e = r.Finish(i == 1); e != nil {
			t.Fatal(e)
		}
		x, e := f.desktop.ReadFile(r.Unpacked.Path + "/b")
		if i == 0 && !os.IsNotExist(e) || i == 1 && string(x) != "素材/b" {
			t.Fatal(e)
		}
	}
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	h := &zip.FileHeader{Name: "链接"}
	h.SetMode(os.ModeSymlink | 0777)
	w, e := z.CreateHeader(h)
	if e != nil {
		t.Fatal(e)
	}
	io.WriteString(w, "../dir")
	z.Close()
	if e = f.desktop.WriteFile("素材/bad.zip", b.Bytes(), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = f.unpack(ctx, "link", "素材/bad.zip"); e != errArchive {
		t.Fatal(e)
	}
	if e = f.desktop.WriteFile("素材/bad.zip", b.Bytes()[:5], 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = f.unpack(ctx, "short", "素材/bad.zip"); e != errArchive {
		t.Fatal(e)
	}
}
func TestFixedCSV(t *testing.T) {
	f := newTestFolder(t, -1)
	src := "素材/表.csv"
	for _, s := range []string{"", strings.Repeat("x,", 64) + "y", "\xff", "a,b\n1", "a\n\"broken"} {
		if e := f.desktop.WriteFile(src, []byte(s), 0600); e != nil {
			t.Fatal(e)
		}
		if _, e := f.table(t.Context(), "bad", station.TaskRequest{Task: "表格概览", Args: []string{src}}); e != errTable {
			t.Fatal(s, e)
		}
	}
	if e := f.desktop.WriteFile(src, []byte("\ufeff地区,销量,备注\n北京,2,\n北京,6,=1&2\n"), 0600); e != nil {
		t.Fatal(e)
	}
	q := station.TaskRequest{Task: "表格统计", Args: []string{src}}
	r, e := f.perform(t.Context(), "ok", q)
	if e != nil {
		t.Fatal(e)
	}
	c := r.Stats.Columns
	if c[0].Distinct != 1 || c[0].Name != "地区" || *c[1].Avg != "4" || *c[2].Nulls != "50.00" {
		t.Fatal(c)
	}
	q.Task = "表格转Excel"
	r, e = f.perform(t.Context(), "export", q)
	if e != nil || r.Finish(true) != nil {
		t.Fatal(e)
	}
	b, e := f.desktop.ReadFile(r.Output.Path)
	if e != nil {
		t.Fatal(e)
	}
	z, e := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if e != nil {
		t.Fatal(e)
	}
	sheet, e := z.Open("xl/worksheets/sheet1.xml")
	if e != nil {
		t.Fatal(e)
	}
	defer sheet.Close()
	xml, e := io.ReadAll(sheet)
	if e != nil || bytes.Contains(xml, []byte("<f>")) || !bytes.Contains(xml, []byte("=1&amp;2")) {
		t.Fatal(string(xml), e)
	}
}
func TestFixedPhoto(t *testing.T) {
	f := newTestFolder(t, -1)
	src := "素材/p.png"
	buf := new(bytes.Buffer)
	im := image.NewNRGBA(image.Rect(0, 0, 4, 2))
	im.Set(0, 0, color.NRGBA{R: 170, A: 0})
	if png.Encode(buf, im) != nil || f.desktop.WriteFile(src, buf.Bytes(), 0600) != nil {
		t.Fatal("image fixture")
	}
	q := station.TaskRequest{Task: "图片转格式", Args: []string{src, "jpeg"}}
	r, e := f.perform(t.Context(), "out", q)
	if e != nil || r.Finish(true) != nil {
		t.Fatal(e)
	}
	b, e := f.desktop.ReadFile(r.Output.Path)
	if e != nil {
		t.Fatal(e)
	}
	got, e := jpeg.Decode(bytes.NewReader(b))
	if e != nil {
		t.Fatal(e)
	}
	red, green, blue, _ := got.At(0, 0).RGBA()
	if min(red, green, blue) < 65000 {
		t.Fatal("matte")
	}
	exif := []byte("\xff\xd8\xff\xe1\x00\x22Exif\x00\x00II\x2a\x00\x08\x00\x00\x00\x01\x00\x12\x01\x03\x00\x01\x00\x00\x00\x06\x00\x00\x00\x00\x00\x00\x00")
	if exifOrientation(exif) != 6 {
		t.Fatal("orientation")
	}
	im.Set(0, 1, color.NRGBA{G: 255, A: 255})
	_, green, _, _ = photo(im, 6, 0, 0).RGBA()
	if green != 65535 {
		t.Fatal("rotation")
	}
	for i := range exif {
		if exifOrientation(exif[:i]) != 1 {
			t.Fatal(i)
		}
	}
}

func TestFixedTierRevocation(t *testing.T) {
	f := newTestFolder(t, -1)
	j := NewFixedJobs(f, 1)
	defer j.Close()
	f.lane <- struct{}{}
	q := station.TaskRequest{Task: "自检"}
	a, e := j.submit(q)
	if e != nil {
		t.Fatal(e)
	}
	b, e := j.submit(q)
	if e != nil {
		t.Fatal(e)
	}
	j.CancelTier("script")
	if b.info.State != "queued" {
		t.Fatal(b.info.State)
	}
	j.CancelTier("task")
	if waitFixed(t, a).State != "cancelled" || waitFixed(t, b).State != "cancelled" {
		t.Fatal("revocation")
	}
	<-f.lane
	c, e := j.submit(q)
	if e != nil || waitFixed(t, c).State != "done" {
		t.Fatal("restored tier", e)
	}
}
