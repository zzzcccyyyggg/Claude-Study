package station

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"net/url"
	"strings"
	"testing"
)

const importRoute = "/api/vm/import-package?name="

var importLocal = []byte("{\"local_only\":true}")

func importPin(name, body string) VMAsset {
	v := fixtureAsset(body)
	v.Name = name
	return v
}
func importFixture(t *testing.T, name string, assets ...VMAsset) (VMArchive, []byte) {
	t.Helper()
	a, b, e := FixtureVMArchive(name, assets)
	if e != nil {
		t.Fatal(e)
	}
	return a, b
}
func TestImportArchiveAndVerify(t *testing.T) {
	ui, _ := testVMUI()
	ui.Status.Online = false
	a, b := importFixture(t, "测试 + x.zip", importPin("share/test.bin", "hello"), importPin("BUILDINFO.txt", "fixture"))
	c, d := importFixture(t, "vm.zip", importPin("BUILDINFO.txt", "guest"))
	i := VMImporter{Archives: []VMArchive{a, c}}
	m := Maintenance{Disk: VMWorkDisk{ID: "keep"}}
	if r := i.Verify(&m, ui, importLocal); r.Status != 409 || !strings.Contains(string(r.Body), a.Name) {
		t.Fatal("missing package was not identified", r)
	}
	post := func(name string, data []byte) VMUIReply {
		return i.Handle(&m, "POST", importRoute+url.QueryEscape(name), data)
	}
	if got := fieldsOf(t, post(a.Name, b)); got["ok"] != true || len(m.Repair) != 0 {
		t.Fatal(got)
	}
	// Modifying the caller's buffer cannot change the cached file.
	b[0] ^= 1
	if r := post(a.Name, b); r.Status != 409 {
		t.Fatal(r)
	}
	if r := i.Verify(&m, ui, importLocal); r.Status != 409 || !strings.Contains(string(r.Body), c.Name) || len(m.Repair) != 0 {
		t.Fatal(r)
	}
	if r := post(c.Name, d); r.Status != 200 {
		t.Fatal(r)
	}
	if r := i.Verify(&m, ui, []byte("{\"local_only\":null}")); r.Status != 400 || len(m.Repair) != 0 {
		t.Fatal(r)
	}
	if v := fieldsOf(t, i.Verify(&m, ui, importLocal)); v["ok"] != false || v["repair_ready"] != true {
		t.Fatal(v)
	}
	if len(m.Repair) != 3 || m.Repair[1].Name != a.Name+"/BUILDINFO.txt" || m.Repair[2].Name != "vm.zip/BUILDINFO.txt" || m.Disk.ID != "keep" || len(m.Installed) != 0 {
		t.Fatal(m)
	}
	// A later cache error must leave the last verified set in place.
	i.cached[c.Name][1] ^= 1
	if e := i.Stage(&m); e == nil || !checkedAssets(m.Repair, m.Repair) {
		t.Fatal(e)
	}
}
func TestImportOnlyDamagedRelease(t *testing.T) {
	ui, _ := testVMUI()
	guest, device := importPin("kernel", "guest"), importPin("share/device", "device")
	a, b := importFixture(t, "guest.zip", guest)
	c, _ := importFixture(t, "device.zip", device)
	i := VMImporter{Archives: []VMArchive{a, c}}
	m := Maintenance{Installed: []VMAsset{guest, device}}
	if r := i.Handle(&m, "POST", importRoute+a.Name, b); r.Status != 200 {
		t.Fatal(r)
	}
	if v := fieldsOf(t, i.Verify(&m, ui, importLocal)); v["ok"] != true || len(m.Repair) != 0 {
		t.Fatal(v)
	}
	m.Installed[0].Data = nil
	if v := fieldsOf(t, i.Verify(&m, ui, importLocal)); v["repair_ready"] != true || !checkedAssets(m.Repair, m.Installed) || m.Installed[0].Data != nil {
		t.Fatal(v)
	}
	m.Repair[1].Data[0] ^= 1
	if string(m.Installed[1].Data) != "device" {
		t.Fatal("shared mutable release data")
	}
}
func TestImportAdmission(t *testing.T) {
	a, b := importFixture(t, "guest.zip", fixtureAsset("abc"))
	i := VMImporter{Archives: []VMArchive{a}}
	m := Maintenance{}
	const media = "application/octet-stream"
	route := importRoute + a.Name
	for _, tc := range []struct {
		method, target, mime string
		data                 []byte
		status               int
	}{
		{"GET", route, media, b, 405}, {"POST", "/api/other", media, b, 404},
		{"POST", route, "application/zip", b, 415}, {"POST", route, "application/json", b, 415},
		{"POST", route + "&name=guest.zip", media, b, 400}, {"POST", importRoute + "Guest.zip", media, b, 400},
		{"POST", importRoute + "../guest.zip", media, b, 400}, {"POST", importRoute + "%xx", media, b, 400},
		{"POST", route, media, b[:len(b)-1], 400}, {"POST", route, media, append(bytes.Clone(b), 0), 400},
		{"POST", route, media, make([]byte, len(b)), 409},
	} {
		r := i.Import(&m, tc.method, tc.target, tc.mime, tc.data)
		if r.Status != tc.status || len(i.cached) != 0 || tc.status == 405 && r.Header["Allow"] != "POST" {
			t.Fatal(tc.target, r)
		}
	}
	m.Verifying = true
	if r := i.Handle(&m, "POST", route, b); r.Status != 409 {
		t.Fatal(r)
	}
	m.Verifying = false
	i.mu.Lock()
	r := i.Handle(&m, "POST", route, b)
	i.mu.Unlock()
	if r.Status != 409 || len(i.cached) != 0 {
		t.Fatal(r)
	}
	if r = i.Import(&m, "POST", route, "Application/Octet-Stream; charset=binary", b); r.Status != 200 {
		t.Fatal(r)
	}
}
func TestImportRejectInvalidCRC(t *testing.T) {
	a, body := importFixture(t, "sample.zip", fixtureAsset("fixture-plaintext"))
	p := bytes.Index(body, []byte("fixture-plaintext"))
	if p < 0 {
		t.Fatal("missing stored member")
	}
	body[p] ^= 1
	// Give the modified bytes matching outer and inner SHA-256 values.
	// The untouched ZIP checksum must still prevent staging.
	a.SHA256 = fmt.Sprintf("%x", sha256.Sum256(body))
	a.Members[0].SHA256 = fmt.Sprintf("%x", sha256.Sum256(body[p:p+len("fixture-plaintext")]))
	if _, err := a.unpack(body); err == nil {
		t.Fatal("invalid ZIP checksum accepted")
	}
}

func TestImportPinnedMembers(t *testing.T) {
	type entry struct {
		name, body string
		mode       fs.FileMode
	}
	good := entry{"share/device", "abc", 0644}
	dir := entry{"share/", "", fs.ModeDir | 0755}
	for _, tc := range []struct {
		name  string
		items []entry
		ok    bool
	}{
		{"optional directory", []entry{dir, good}, true},
		{"deflate", []entry{good}, true},
		{"missing", []entry{dir}, false},
		{"duplicate", []entry{good, good}, false},
		{"duplicate directory", []entry{dir, dir, good}, false},
		{"unexpected", []entry{good, {"extra", "abc", 0644}}, false},
		{"unlisted directory", []entry{good, {"else/", "", fs.ModeDir | 0755}}, false},
		{"traversal", []entry{{"../device", "abc", 0644}}, false},
		{"symlink", []entry{{"share/device", "abc", fs.ModeSymlink | 0777}}, false},
		{"bad size", []entry{{"share/device", "abcd", 0644}}, false},
		{"bad digest", []entry{{"share/device", "xyz", 0644}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var raw bytes.Buffer
			z := zip.NewWriter(&raw)
			for _, item := range tc.items {
				h := &zip.FileHeader{Name: item.name, Method: zip.Deflate}
				h.SetMode(item.mode)
				w, e := z.CreateHeader(h)
				if e != nil {
					t.Fatal(e)
				}
				if item.body != "" {
					if _, e = w.Write([]byte(item.body)); e != nil {
						t.Fatal(e)
					}
				}
			}
			if e := z.Close(); e != nil {
				t.Fatal(e)
			}
			// Supply an independent outer pin so malformed ZIPs exercise the inner checks.
			a := VMArchive{Name: "test.zip", Members: []VMAsset{importPin(good.name, good.body)}, Size: int64(raw.Len()), SHA256: fmt.Sprintf("%x", sha256.Sum256(raw.Bytes()))}
			i := VMImporter{Archives: []VMArchive{a}}
			m := Maintenance{}
			if r := i.Handle(&m, "POST", importRoute+a.Name, raw.Bytes()); r.Status != 200 {
				t.Fatal(r)
			}
			if e := i.Stage(&m); (e == nil) != tc.ok || (len(m.Repair) > 0) != tc.ok {
				t.Fatal(e, m.Repair)
			}
		})
	}
}
