package vmagent

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"io"
	"os"
	"path"
	"strconv"
	"strings"
	"testing"
	"time"

	"wscompute/proto"
	"wscompute/station"
)

func publishFixedZIP(t *testing.T, f *FolderService, id string, files []string) ([]byte, string) {
	t.Helper()
	q := station.TaskRequest{Task: "ZIP打包", Args: files}
	if err := q.Validate(); err != nil {
		t.Fatal(err)
	}
	r, err := f.perform(t.Context(), id, q)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Finish(true); err != nil {
		t.Fatal(err)
	}
	want := "成果/packed-" + id + ".zip"
	if r.Output == nil || r.Output.Path != want {
		t.Fatalf("ZIP output %+v", r.Output)
	}
	body, err := f.desktop.ReadFile(want)
	if err != nil || int64(len(body)) != r.Output.Bytes {
		t.Fatal(err, len(body), r.Output)
	}
	return body, want
}

func TestFixedZIPHeaderAndBytes(t *testing.T) {
	f := newTestFolder(t, 1<<20)
	files := []string{"素材/甲/记录.txt", "素材/b.csv", "素材/empty"}
	contents := []string{"合成内容\n", "x,y\n1,2\n", ""}
	if err := f.desktop.Mkdir("素材/甲", 0700); err != nil {
		t.Fatal(err)
	}
	for i, name := range files {
		if err := f.desktop.WriteFile(name, []byte(contents[i]), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var first []byte
	for pass, year := range []int{2001, 2025} {
		for i, name := range files {
			stamp := time.Date(year, 4, 5, 6, 7, 8+i*2, 0, time.UTC)
			if err := f.desktop.Chtimes(name, stamp, stamp); err != nil {
				t.Fatal(err)
			}
		}
		data, _ := publishFixedZIP(t, f, strings.Repeat(string(rune('a'+pass)), 26), files)
		if pass == 0 {
			first = data
			t.Logf("three-member archive: %d bytes", len(data))
		} else if !bytes.Equal(first, data) {
			t.Errorf("identical logical files changed ZIP bytes after mtime change (%d and %d bytes)", len(first), len(data))
		}
		z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil || len(z.File) != len(files) {
			t.Fatal(err)
		}
		// zip.Reader exposes the central directory. Inspect local headers
		// separately, following the offsets from those directory records.
		le := binary.LittleEndian
		central := int(le.Uint32(data[len(data)-6:]))
		for i, v := range z.File {
			if v.Name != strings.TrimPrefix(files[i], "素材/") || v.Method != zip.Deflate {
				t.Fatal(v.Name, v.Method)
			}
			if v.ModifiedDate != 0x21 || v.ModifiedTime != 0 || len(v.Extra) != 0 {
				t.Errorf("%q central date=%#x time=%#x extra=%d", v.Name, v.ModifiedDate, v.ModifiedTime, len(v.Extra))
			}
			row := data[central:]
			if le.Uint32(row) != 0x02014b50 {
				t.Fatal("missing central directory header")
			}
			local := data[le.Uint32(row[42:]):]
			if le.Uint32(local) != 0x04034b50 || le.Uint16(local[8:]) != zip.Deflate || le.Uint16(local[10:]) != 0 || le.Uint16(local[12:]) != 0x21 || le.Uint16(local[28:]) != 0 {
				t.Errorf("%q unexpected local header date=%#x time=%#x extra=%d", v.Name, le.Uint16(local[12:]), le.Uint16(local[10:]), le.Uint16(local[28:]))
			}
			central += 46 + int(le.Uint16(row[28:])) + int(le.Uint16(row[30:])) + int(le.Uint16(row[32:]))
			in, err := v.Open()
			if err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(in)
			if e := in.Close(); err != nil || e != nil || string(got) != contents[i] {
				t.Fatal(i, err, e, string(got))
			}
			st, err := f.desktop.Stat(files[i])
			if err != nil || st.ModTime().UTC().Year() != year {
				t.Fatal("input timestamp changed", err)
			}
		}
	}
}

func zipDepthName(n int) string {
	return "素材/" + strings.Repeat("d/", n-2) + "a.txt"
}
func zipByteName(n int) string {
	prefix := "素材/" + strings.Repeat(strings.Repeat("字", 83)+"/", 3)
	left := n - len(prefix) - len(".txt")
	return prefix + strings.Repeat("中", left/3) + strings.Repeat("x", left%3) + ".txt"
}

func TestFixedZIPRejectBeforeEnqueue(t *testing.T) {
	for _, tc := range []struct{ name, member string }{
		{"depth", zipDepthName(31)}, {"bytes", zipByteName(982)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTestFolder(t, 1<<20)
			j := NewFixedJobs(f, 1)
			defer j.Close()
			q := station.TaskRequest{Task: "ZIP打包", Args: []string{tc.member, "成果/b.txt"}}
			if err := q.Validate(); err != nil {
				t.Fatalf("source paths should be valid: %v", err)
			}
			m, err := proto.NewMsg("run", 44, q)
			if err != nil {
				t.Fatal(err)
			}
			reply, err := j.Handle(t.Context(), m)
			var failure proto.ErrorBody
			if err != nil || reply.ID != 44 || reply.T != "error" || reply.Decode(&failure) != nil || failure.Code != "badrequest" || len(j.List(false)) != 0 {
				t.Fatalf("run=%s %s err=%v jobs=%d", reply.T, reply.Body, err, len(j.List(false)))
			}
			if f.AddedBytes() != 0 {
				t.Fatal("rejected job changed usage")
			}
		})
	}
}

func TestFixedZIPTooDeepCannotRoundTrip(t *testing.T) {
	f := newTestFolder(t, 1<<20)
	files := []string{zipDepthName(31), "成果/b.txt"}
	if err := f.desktop.MkdirAll(path.Dir(files[0]), 0700); err != nil {
		t.Fatal(err)
	}
	for _, p := range files {
		if err := f.desktop.WriteFile(p, []byte("abc"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	r, err := f.perform(t.Context(), "deep", station.TaskRequest{Task: "ZIP打包", Args: files})
	if err == nil {
		if e := r.Finish(true); e != nil {
			t.Fatal(e)
		}
		got, e := f.unpack(t.Context(), strings.Repeat("a", 26), r.Output.Path)
		_ = got.Finish(false)
		t.Fatalf("created ZIP with a 31-component member, unpack=%v", e)
	}
	if err != errArchive {
		t.Fatal(err)
	}
	if _, err := f.desktop.Lstat("成果/packed-deep.zip"); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if f.AddedBytes() != 0 {
		t.Fatal("failed pack changed usage")
	}
}

func TestFixedZIPMemberLimits(t *testing.T) {
	batch := make([]string, 65)
	for i := range batch {
		batch[i] = "素材/file-" + strconv.Itoa(i)
	}
	for _, tc := range []struct {
		name  string
		files []string
		ok    bool
	}{
		{"depth30", []string{zipDepthName(30), "成果/b.txt"}, true},
		{"depth31", []string{zipDepthName(31), "成果/b.txt"}, false},
		{"bytes981", []string{zipByteName(981), "成果/b.txt"}, true},
		{"bytes982", []string{zipByteName(982), "成果/b.txt"}, false},
		{"trim-depth", []string{"素材/组/" + zipDepthName(30), "素材/组/b.txt"}, true},
		{"trim-bytes", []string{"素材/组/" + zipByteName(981), "素材/组/b.txt"}, true},
		{"single-deep-source", []string{zipDepthName(32)}, true},
		{"single-long-source", []string{zipByteName(1000)}, true},
		{"logical-basenames", []string{"甲.txt", "乙.txt"}, true},
		{"none", nil, false},
		{"last-count", batch[:64], true},
		{"too-many", batch, false},
		{"collision", []string{"素材/a", "素材/A"}, false},
		{"not-file", []string{"素材/目录/"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ValidateZIPMembers(tc.files); (got == nil) != tc.ok {
				t.Fatalf("got %v, want success=%v", got, tc.ok)
			}
		})
	}
	if n := len(zipByteName(981)); n != 981 {
		t.Fatal(n)
	}
	if n := len(zipByteName(982)); n != 982 {
		t.Fatal(n)
	}
	if n := len(strings.Split(zipDepthName(30), "/")); n != 30 {
		t.Fatal(n)
	}
	l := layout{}
	if l.add(zipDepthName(30)+"/", true) != nil || l.add(zipDepthName(31)+"/", true) != errArchive {
		t.Fatal("directory depth reserve")
	}
	l = layout{}
	if l.add(zipByteName(981)+"/", true) != nil || l.add(zipByteName(982)+"/", true) != errArchive {
		t.Fatal("directory byte reserve")
	}
}

func TestFixedZIPBoundaryRoundTrip(t *testing.T) {
	for _, prefix := range []string{"", "素材/批次-7/"} {
		name := "direct"
		if prefix != "" {
			name = "staged"
		}
		t.Run(name, func(t *testing.T) {
			f := newTestFolder(t, 1<<20)
			logical := []string{zipDepthName(30), zipByteName(981), "成果/b.txt"}
			files := []string{prefix + logical[0], prefix + logical[1], logical[2]}
			if prefix != "" {
				// A staged source can be longer than the member. The result
				// source is in a different directory, outside this batch.
				f.ArchivePath = func(s string) string { return strings.TrimPrefix(s, prefix) }
				if ValidateZIPMembers(files) == nil {
					t.Fatal("fixture failed to exercise the private prefix")
				}
			}
			for _, p := range files {
				if err := f.desktop.MkdirAll(path.Dir(p), 0700); err != nil {
					t.Fatal(err)
				}
				if err := f.desktop.WriteFile(p, []byte("abc"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			data, archive := publishFixedZIP(t, f, strings.Repeat("a", 26), files)
			z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
			if err != nil || len(z.File) != len(logical) {
				t.Fatal(err)
			}
			id := strings.Repeat("b", 26)
			result, err := f.unpack(t.Context(), id, archive)
			if err != nil {
				t.Fatal(err)
			}
			if err = result.Finish(true); err != nil {
				t.Fatal(err)
			}
			u := result.Unpacked
			if u == nil || u.Path != "成果/unpacked-"+id || u.Files != len(logical) || u.Bytes != 9 {
				t.Fatal(u)
			}
			for i, v := range z.File {
				if v.Name != logical[i] {
					t.Fatal("wrong member", v.Name)
				}
				p := u.Path + "/" + v.Name
				if i == 0 && len(strings.Split(p, "/")) != 32 || i == 1 && len(p) != 1024 {
					t.Fatal("not at boundary", i, len(p))
				}
				if got, err := f.desktop.ReadFile(p); err != nil || string(got) != "abc" {
					t.Fatal(i, err, string(got))
				}
			}
		})
	}
}

func TestFixedZIPLegacyTimestamps(t *testing.T) {
	f := newTestFolder(t, 1<<20)
	const data = "保留旧内容"
	const file = "素材/旧资料.txt"
	if err := f.desktop.WriteFile(file, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	// Reproduce an earlier, timestamped archive in memory without changing
	// the new writer or using a previously saved user file.
	var legacy bytes.Buffer
	zw := zip.NewWriter(&legacy)
	h := &zip.FileHeader{Name: path.Base(file), Method: zip.Deflate, Modified: time.Date(2022, 1, 2, 3, 4, 6, 0, time.UTC)}
	out, err := zw.CreateHeader(h)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.WriteString(out, data); err != nil {
		t.Fatal(err)
	}
	if err = zw.Close(); err != nil {
		t.Fatal(err)
	}
	const archive = "素材/历史.zip"
	old := legacy.Bytes()
	if err = f.desktop.WriteFile(archive, old, 0600); err != nil {
		t.Fatal(err)
	}
	result, err := f.unpack(t.Context(), strings.Repeat("a", 26), archive)
	if err != nil {
		t.Fatal(err)
	}
	if err = result.Finish(true); err != nil {
		t.Fatal(err)
	}
	if got, err := f.desktop.ReadFile(result.Unpacked.Path + "/" + path.Base(file)); err != nil || string(got) != data {
		t.Fatal(string(got), err)
	}
	current, _ := publishFixedZIP(t, f, strings.Repeat("b", 26), []string{file})
	if legacy.Len()-len(current) != 18 {
		t.Fatalf("legacy size=%d current=%d", legacy.Len(), len(current))
	}
	if got, err := f.desktop.ReadFile(archive); err != nil || !bytes.Equal(got, old) {
		t.Fatal("legacy archive changed", err)
	}
}

func TestFixedZIPStagedPreflight(t *testing.T) {
	f := newTestFolder(t, 1<<20)
	logical := []string{zipDepthName(31), "成果/b.txt"}
	// Each physical path is short here. Its projected member still has
	// to meet the same reserve, before creating a temporary result.
	checked := 0
	f.ArchivePath = func(name string) string {
		dir, err := f.desktop.Open("成果")
		if err != nil {
			t.Fatal(err)
		}
		items, err := dir.ReadDir(-1)
		dir.Close()
		if err != nil || len(items) != 0 {
			t.Fatalf("created output before mapping %q: %v %v", name, items, err)
		}
		checked++
		return logical[checked-1]
	}
	_, err := f.perform(t.Context(), "projected", station.TaskRequest{Task: "ZIP打包", Args: []string{"素材/a.txt", "素材/b.txt"}})
	if err != errArchive || checked != 2 || f.AddedBytes() != 0 {
		t.Fatalf("calls=%d err=%v used=%d", checked, err, f.AddedBytes())
	}
}
