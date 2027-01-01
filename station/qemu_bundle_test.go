package station

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"testing"
)

func stationLabBase(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	if _, err := z.Write([]byte("base cpio")); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func stationLabFixture(t *testing.T) StationLabBundleConfig {
	return StationLabBundleConfig{
		BaseArchive: stationLabBase(t), Init: []byte("#!/init\n"),
		PackageInit: []byte("# package\n"), Proto: []byte("PROTO\n"), VMAgent: []byte("AGENT\n"), Tool: "inventory",
		Inputs: []StationLabInput{{Path: "z.txt", Data: []byte("z")}, {Path: "a/b.txt", Data: []byte("abc")}},
	}
}

type cpioEntryFixture struct {
	Name string
	Data []byte
	Mode uint32
}

func parseStationLabOverlay(t *testing.T, raw []byte, baseLen int) []cpioEntryFixture {
	t.Helper()
	off := (baseLen + 3) &^ 3
	var out []cpioEntryFixture
	for {
		if len(raw)-off < 110 || string(raw[off:off+6]) != "070701" {
			t.Fatalf("invalid cpio header at %d", off)
		}
		parse := func(start int) uint32 {
			n, err := strconv.ParseUint(string(raw[off+start:off+start+8]), 16, 32)
			if err != nil {
				t.Fatalf("invalid cpio field at %d: %v", off+start, err)
			}
			return uint32(n)
		}
		mode, size, nameSize := parse(14), parse(54), parse(94)
		nameStart := off + 110
		nameEnd := nameStart + int(nameSize)
		if nameSize == 0 || nameEnd > len(raw) || raw[nameEnd-1] != 0 {
			t.Fatalf("invalid cpio name size %d", nameSize)
		}
		name := string(raw[nameStart : nameEnd-1])
		dataStart := (nameEnd + 3) &^ 3
		dataEnd := dataStart + int(size)
		if dataEnd > len(raw) {
			t.Fatalf("invalid cpio data size %d", size)
		}
		if name == "TRAILER!!!" {
			return out
		}
		out = append(out, cpioEntryFixture{Name: name, Mode: mode, Data: append([]byte(nil), raw[dataStart:dataEnd]...)})
		off = (dataEnd + 3) &^ 3
	}
}

func digestFixture(b []byte) string { sum := sha256.Sum256(b); return hex.EncodeToString(sum[:]) }

func TestBuildStationLabBundleIsDeterministicAndManifestBound(t *testing.T) {
	cfg := stationLabFixture(t)
	a, err := BuildStationLabBundle(cfg)
	if err != nil {
		t.Fatal(err)
	}
	b, err := BuildStationLabBundle(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.Data, b.Data) || a.SHA256 != b.SHA256 {
		t.Fatal("bundle is not deterministic")
	}
	sum := sha256.Sum256(a.Data)
	if a.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("bundle digest = %s", a.SHA256)
	}
	entries := parseStationLabOverlay(t, a.Data, len(cfg.BaseArchive))
	var names []string
	byName := make(map[string][]byte)
	for _, entry := range entries {
		names = append(names, entry.Name)
		byName[entry.Name] = entry.Data
	}
	wantNames := []string{"init", "app", "app/stationlab", "app/stationlab/__init__.py", "app/stationlab/proto.py", "app/stationlab/vm_agent.py", "request.json", "input", "input/" + digestFixture([]byte("abc")), "input/" + digestFixture([]byte("z"))}
	if fmt.Sprint(names) != fmt.Sprint(wantNames) {
		t.Fatalf("entry names = %v, want %v", names, wantNames)
	}
	var request struct {
		Files []struct {
			Path string `json:"path"`
			SHA  string `json:"sha"`
			Size int    `json:"size"`
		} `json:"files"`
		Tool string `json:"tool"`
	}
	if err := json.Unmarshal(byName["request.json"], &request); err != nil {
		t.Fatal(err)
	}
	if request.Tool != cfg.Tool || len(request.Files) != 2 || request.Files[0].Path != "a/b.txt" || request.Files[1].Path != "z.txt" {
		t.Fatalf("manifest = %#v", request)
	}
	if string(byName["input/"+digestFixture([]byte("abc"))]) != "abc" {
		t.Fatal("input content mismatch")
	}
}

func TestBuildStationLabBundleRejectsUnsafeManifest(t *testing.T) {
	base := stationLabFixture(t)
	for name, mutate := range map[string]func(*StationLabBundleConfig){
		"bad tool":       func(c *StationLabBundleConfig) { c.Tool = "shell" },
		"bad path":       func(c *StationLabBundleConfig) { c.Inputs[0].Path = "../escape" },
		"absolute path":  func(c *StationLabBundleConfig) { c.Inputs[0].Path = "/absolute" },
		"duplicate case": func(c *StationLabBundleConfig) { c.Inputs[1].Path = "Z.TXT" },
		"file directory conflict": func(c *StationLabBundleConfig) {
			c.Inputs = append(c.Inputs, StationLabInput{Path: "a", Data: []byte("dir conflict")})
		},
		"invalid base": func(c *StationLabBundleConfig) { c.BaseArchive = []byte("not gzip") },
	} {
		cfg := base
		cfg.Inputs = append([]StationLabInput(nil), base.Inputs...)
		mutate(&cfg)
		if _, err := BuildStationLabBundle(cfg); err == nil || !errors.Is(err, errStationLabBundle) {
			t.Errorf("%s error = %v", name, err)
		}
	}
}

func TestBuildStationLabBundleBoundsBaseExpansion(t *testing.T) {
	var compressed bytes.Buffer
	z := gzip.NewWriter(&compressed)
	if _, err := z.Write(bytes.Repeat([]byte{'x'}, stationLabMaxBaseBytes+1)); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := stationLabFixture(t)
	cfg.BaseArchive = compressed.Bytes()
	if _, err := BuildStationLabBundle(cfg); err == nil || !errors.Is(err, errStationLabBundle) {
		t.Fatalf("oversized base error = %v", err)
	}
}
