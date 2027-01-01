package station

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// StationLabInput is one input file copied into the fixed /input/<sha256>
// namespace of a Station Lab guest. Path is the logical name recorded in
// request.json. The guest never uses it as a host path.
type StationLabInput struct {
	Path string
	Data []byte
}

// StationLabBundleConfig describes the small append-only initramfs overlay
// used by stationlab/linux.py. BaseArchive is the already-built compressed
// cpio archive. The remaining fields are the reviewed files added after its
// four-byte alignment boundary.
type StationLabBundleConfig struct {
	BaseArchive []byte
	Init        []byte
	PackageInit []byte
	Proto       []byte
	VMAgent     []byte
	Tool        string
	Inputs      []StationLabInput
}

// StationLabBundle is a ready-to-write initrd and its digest. BuildStationLab
// never writes a file, starts a process, invokes a shell or accesses a network.
type StationLabBundle struct {
	Data   []byte
	SHA256 string
}

const (
	stationLabMaxInputs       = 300
	stationLabMaxInputBytes   = 8 << 20
	stationLabMaxProjectBytes = 24 << 20
	stationLabMaxPathBytes    = 225
	stationLabMaxBaseBytes    = 64 << 20
)

var errStationLabBundle = errors.New("invalid Station Lab guest bundle")

var stationLabTools = map[string]struct{}{
	"table": {}, "text": {}, "inventory": {}, "archive": {}, "check": {}, "pycheck": {},
}

// BuildStationLabBundle reproduces the append-only newc overlay used by the
// local Station Lab. It accepts only the fixed application files and the
// bounded input manifest observed in the guest protocol.
func BuildStationLabBundle(cfg StationLabBundleConfig) (StationLabBundle, error) {
	if len(cfg.BaseArchive) < 2 || cfg.BaseArchive[0] != 0x1f || cfg.BaseArchive[1] != 0x8b ||
		len(cfg.Init) == 0 || len(cfg.PackageInit) == 0 || len(cfg.Proto) == 0 || len(cfg.VMAgent) == 0 {
		return StationLabBundle{}, errStationLabBundle
	}
	if _, ok := stationLabTools[cfg.Tool]; !ok {
		return StationLabBundle{}, errStationLabBundle
	}
	// Validate that the base is at least a readable gzip stream. The bytes are
	// copied unchanged so the caller can use the same verified artifact.
	zr, err := gzip.NewReader(bytes.NewReader(cfg.BaseArchive))
	if err != nil {
		return StationLabBundle{}, fmt.Errorf("%w: base archive: %v", errStationLabBundle, err)
	}
	if _, err := io.CopyN(io.Discard, zr, stationLabMaxBaseBytes+1); err == nil {
		_ = zr.Close()
		return StationLabBundle{}, errStationLabBundle
	} else if !errors.Is(err, io.EOF) {
		_ = zr.Close()
		return StationLabBundle{}, fmt.Errorf("%w: base archive: %v", errStationLabBundle, err)
	}
	if err := zr.Close(); err != nil {
		return StationLabBundle{}, fmt.Errorf("%w: base archive: %v", errStationLabBundle, err)
	}
	inputs, err := normalizeStationLabInputs(cfg.Inputs)
	if err != nil {
		return StationLabBundle{}, err
	}
	var out bytes.Buffer
	if _, err := out.Write(cfg.BaseArchive); err != nil {
		return StationLabBundle{}, err
	}
	writePadding(&out, out.Len())
	a := newCpioWriter(&out)
	if err := a.add("init", cfg.Init, 0o100755); err != nil {
		return StationLabBundle{}, err
	}
	for _, file := range []struct {
		name string
		data []byte
	}{
		{"app/stationlab/__init__.py", cfg.PackageInit},
		{"app/stationlab/proto.py", cfg.Proto},
		{"app/stationlab/vm_agent.py", cfg.VMAgent},
	} {
		if err := a.add(file.name, file.data, 0o100644); err != nil {
			return StationLabBundle{}, err
		}
	}
	request, err := compactStationLabJSON(struct {
		Files []stationLabManifestEntry `json:"files"`
		Tool  string                    `json:"tool"`
	}{Files: stationLabManifest(inputs), Tool: cfg.Tool})
	if err != nil {
		return StationLabBundle{}, err
	}
	if err := a.add("request.json", request, 0o100644); err != nil {
		return StationLabBundle{}, err
	}
	for _, input := range inputs {
		hash := sha256.Sum256(input.Data)
		if err := a.add("input/"+hex.EncodeToString(hash[:]), input.Data, 0o100644); err != nil {
			return StationLabBundle{}, err
		}
	}
	if err := a.finish(); err != nil {
		return StationLabBundle{}, err
	}
	sum := sha256.Sum256(out.Bytes())
	return StationLabBundle{Data: out.Bytes(), SHA256: hex.EncodeToString(sum[:])}, nil
}

type stationLabManifestEntry struct {
	Path string `json:"path"`
	SHA  string `json:"sha"`
	Size int    `json:"size"`
}

func stationLabManifest(inputs []StationLabInput) []stationLabManifestEntry {
	out := make([]stationLabManifestEntry, 0, len(inputs))
	for _, input := range inputs {
		sum := sha256.Sum256(input.Data)
		out = append(out, stationLabManifestEntry{Path: input.Path, SHA: hex.EncodeToString(sum[:]), Size: len(input.Data)})
	}
	return out
}

func compactStationLabJSON(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte{'\n'}), nil
}

func normalizeStationLabInputs(inputs []StationLabInput) ([]StationLabInput, error) {
	if len(inputs) > stationLabMaxInputs {
		return nil, errStationLabBundle
	}
	out := make([]StationLabInput, len(inputs))
	copy(out, inputs)
	seen := make(map[string]struct{}, len(inputs))
	var total int
	for i := range out {
		name, err := validateStationLabPath(out[i].Path)
		if err != nil {
			return nil, err
		}
		out[i].Path = name
		key := strings.ToLower(name)
		if _, ok := seen[key]; ok {
			return nil, errStationLabBundle
		}
		seen[key] = struct{}{}
		if len(out[i].Data) > stationLabMaxInputBytes || total > stationLabMaxProjectBytes-len(out[i].Data) {
			return nil, errStationLabBundle
		}
		total += len(out[i].Data)
	}
	for _, input := range out {
		parts := strings.Split(input.Path, "/")
		for i := 1; i < len(parts); i++ {
			if _, exists := seen[strings.ToLower(strings.Join(parts[:i], "/"))]; exists {
				return nil, errStationLabBundle
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

func validateStationLabPath(raw string) (string, error) {
	if raw == "" || len([]byte(raw)) > stationLabMaxPathBytes || strings.ContainsAny(raw, "\x00\r\n<>:\\|?*") {
		return "", errStationLabBundle
	}
	if strings.ContainsRune(raw, '\uFFFD') || !utf8.ValidString(raw) || path.IsAbs(raw) || path.Clean(raw) != raw {
		return "", errStationLabBundle
	}
	parts := strings.Split(raw, "/")
	if len(parts) > 24 {
		return "", errStationLabBundle
	}
	for _, part := range parts {
		if part == "" || part == "." || part == ".." || strings.HasSuffix(part, " ") || strings.HasSuffix(part, ".") || len([]byte(part)) > 240 || isStationLabDevice(part) {
			return "", errStationLabBundle
		}
		for _, r := range part {
			if unicode.IsControl(r) || r >= 0xd800 && r <= 0xdfff {
				return "", errStationLabBundle
			}
		}
	}
	return raw, nil
}

func isStationLabDevice(part string) bool {
	base := strings.TrimRight(part, " .")
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	switch strings.ToUpper(base) {
	case "CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9", "LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	default:
		return false
	}
}

type cpioWriter struct {
	w     io.Writer
	ino   uint32
	names map[string]struct{}
}

func newCpioWriter(w io.Writer) *cpioWriter {
	return &cpioWriter{w: w, names: make(map[string]struct{})}
}

func (a *cpioWriter) add(name string, data []byte, mode uint32) error {
	if name == "" || strings.HasPrefix(name, "/") || name == "." || name == ".." {
		return errStationLabBundle
	}
	if _, ok := a.names[name]; ok {
		return nil
	}
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		if err := a.add(name[:i], nil, 0o040755); err != nil {
			return err
		}
	}
	a.names[name] = struct{}{}
	a.ino++
	rawName := append([]byte(name), 0)
	parts := []uint32{a.ino, mode, 0, 0, 1, 0, uint32(len(data)), 0, 1, 0, 0, uint32(len(rawName)), 0}
	var header bytes.Buffer
	header.WriteString("070701")
	for _, part := range parts {
		fmt.Fprintf(&header, "%08x", part)
	}
	if _, err := a.w.Write(header.Bytes()); err != nil {
		return err
	}
	if _, err := a.w.Write(rawName); err != nil {
		return err
	}
	writePadding(a.w, header.Len()+len(rawName))
	if _, err := a.w.Write(data); err != nil {
		return err
	}
	writePadding(a.w, len(data))
	return nil
}

func (a *cpioWriter) finish() error { return a.add("TRAILER!!!", nil, 0) }

func writePadding(w io.Writer, n int) {
	if rem := n % 4; rem != 0 {
		_, _ = w.Write(make([]byte, 4-rem))
	}
}
