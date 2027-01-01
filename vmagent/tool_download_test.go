package vmagent

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"wscompute/vmproto"
)

type toolTestTransport func(*http.Request) (*http.Response, error)

func (f toolTestTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestToolDownloadTransport(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://host.invalid")
	base := NewLinuxToolchainRunner().HTTP
	transport, ok := base.Transport.(*http.Transport)
	if !ok || transport.Proxy == nil || transport.DialContext == nil || !transport.DisableCompression ||
		transport.TLSHandshakeTimeout != 20*time.Second || transport.ResponseHeaderTimeout != 45*time.Second {
		t.Fatal("unexpected transport")
	}
	req, err := http.NewRequest("GET", "https://example.invalid/path", nil)
	if err != nil {
		t.Fatal(err)
	}
	proxy, e := transport.Proxy(req)
	if e != nil || proxy.String() != ToolProxyURL {
		t.Fatal(proxy, e)
	}
	for _, tc := range []struct {
		url    string
		n      int
		accept bool
	}{
		{"https://example.invalid/path", 7, true}, {"https://example.invalid", 8, false},
		{"http://example.invalid", 1, false}, {"https://name@example.invalid", 1, false},
	} {
		request, err := http.NewRequest("GET", tc.url, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := base.CheckRedirect(request, make([]*http.Request, tc.n)); (got == nil) != tc.accept {
			t.Errorf("redirect %s %d: %v", tc.url, tc.n, got)
		}
	}
	if toolArchiveLimit != 512<<20 || toolExtractLimit != 2<<30 || toolStreamLimit != 2304<<20 || toolEntryLimit != 150000 {
		t.Fatal("wrong observed archive limits")
	}
}

func TestToolDownloadDigestsAndStatus(t *testing.T) {
	content := "tiny local fixture"
	for _, mode := range []string{"ok", "redirect", "bad-redirect", "error", "partial", "declared-too-large", "digest", "cancel", "userinfo", "http"} {
		t.Run(mode, func(t *testing.T) {
			root := aptTestRoot(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			pin := vmproto.ToolchainPin{ID: "go@1.26", URL: "https://example.invalid/fixed", SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(content)))}
			switch mode {
			case "cancel":
				cancel()
			case "digest":
				pin.SHA256 = strings.Repeat("a", 64)
			case "userinfo":
				pin.URL = "https://name@example.invalid/"
			case "http":
				pin.URL = "http://example.invalid/"
			}
			calls := 0
			transport := toolTestTransport(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.Method != "GET" {
					t.Fatal(req.Method)
				}
				response := &http.Response{StatusCode: 200, Header: make(http.Header), Request: req,
					Body: io.NopCloser(strings.NewReader(content)), ContentLength: int64(len(content))}
				switch mode {
				case "redirect", "bad-redirect":
					if calls == 1 {
						response.StatusCode = 302
						response.Header.Set("Location", "https://mirror.invalid/new")
						if mode == "bad-redirect" {
							response.Header.Set("Location", "http://mirror.invalid/new")
						}
					}
				case "error":
					return nil, errors.New("fixture failure")
				case "partial":
					response.StatusCode = 206
				case "declared-too-large":
					response.ContentLength = toolArchiveLimit + 1
				}
				return response, nil
			})
			tmp, err := downloadToolArchive(ctx, root, toolHTTPClient(&http.Client{Transport: transport}), pin)
			if mode == "ok" || mode == "redirect" {
				if err != nil {
					t.Fatal(err)
				}
				b, e := root.ReadFile(tmp)
				if e != nil || string(b) != content {
					t.Fatal("bad content", e)
				}
				if mode == "redirect" && calls != 2 {
					t.Fatal("not redirected")
				}
				return
			}
			if err == nil || tmp != "" {
				t.Fatalf("unexpected success %v", tmp)
			}
			if files, e := fs.ReadDir(root.FS(), "."); e != nil || len(files) != 0 {
				t.Fatal("leftover temp", files, e)
			}
			if (mode == "cancel" || mode == "userinfo" || mode == "http") && calls != 0 || mode == "bad-redirect" && calls != 1 {
				t.Fatal("unexpected request", calls)
			}
		})
	}
}

func sampleToolArchive(t *testing.T, format, name, contents string, mode os.FileMode) []byte {
	t.Helper()
	var buf bytes.Buffer
	check := func(e error) {
		if e != nil {
			t.Fatal(e)
		}
	}
	if format == "tar.gz" {
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		check(tw.WriteHeader(&tar.Header{Name: "./sdk/", Typeflag: tar.TypeDir, Mode: 0755}))
		check(tw.WriteHeader(&tar.Header{Name: "./sdk/" + name, Typeflag: tar.TypeReg, Size: int64(len(contents)), Mode: int64(mode)}))
		_, e := tw.Write([]byte(contents))
		check(e)
		check(tw.Close())
		check(gz.Close())
	} else {
		zw := zip.NewWriter(&buf)
		h := &zip.FileHeader{Name: "sdk/" + name, Method: zip.Deflate}
		h.SetMode(mode)
		wr, e := zw.CreateHeader(h)
		check(e)
		_, e = io.WriteString(wr, contents)
		check(e)
		check(zw.Close())
	}
	return buf.Bytes()
}

func TestToolArchivePublish(t *testing.T) {
	for _, format := range []string{"tar.gz", "zip"} {
		t.Run(format, func(t *testing.T) {
			root := aptTestRoot(t)
			const target = "tools/maven-3.9"
			if toolDirName("maven@3.9") != "maven-3.9" || toolBinary("maven@3.9") != "mvn" || toolBinary("python@3.12") != "python3" ||
				toolBinary("java@21") != "java" {
				t.Fatal("binary mapping")
			}
			pin := vmproto.ToolchainPin{ID: "maven@3.9", Root: "sdk", Format: format, Version: "3.9.1", SHA256: strings.Repeat("a", 64)}
			runner := NewLinuxToolchainRunner()
			install := func(name, data string, mode os.FileMode) error {
				t.Helper()
				archive := sampleToolArchive(t, format, name, data, mode)
				if err := root.WriteFile("in", archive, 0600); err != nil {
					t.Fatal(err)
				}
				return runner.installToolArchive(t.Context(), root, "in", pin, target)
			}
			check := func(body, version string) {
				t.Helper()
				got, err := root.ReadFile(target + "/bin/mvn")
				if err != nil || string(got) != body {
					t.Fatalf("got %q %v", got, err)
				}
				r, err := readArchiveReceipt(root, target, pin.ID)
				if err != nil || r.ID != pin.ID || r.Version != version || r.SHA256 != pin.SHA256 {
					t.Fatal("receipt", r, err)
				}
				if items, e := fs.ReadDir(root.FS(), "tools"); e != nil || len(items) != 1 || items[0].Name() != "maven-3.9" {
					t.Fatal("leaked staging tree", items, e)
				}
				if runtime.GOOS == "linux" {
					st, e := root.Stat(target + "/bin/mvn")
					if e != nil || st.Mode().Perm() != 0755 {
						t.Fatal("file mode", st, e)
					}
				}
			}
			if err := install("bin/mvn", "first", 0777); err != nil {
				t.Fatal(err)
			}
			check("first", "3.9.1")
			pin.Version = "3.9.2"
			for _, bad := range []string{"bin/wrong", "../escape", toolReceiptFile, toolReceiptFile + "/x"} {
				if err := install(bad, "bad", 0755); err == nil {
					t.Fatalf("accepted %q", bad)
				}
				check("first", "3.9.1")
			}
			if runtime.GOOS == "linux" {
				if err := install("bin/mvn", "no-exec", 0644); err == nil {
					t.Fatal("accepted non-executable")
				}
				check("first", "3.9.1")
			}
			if err := install("bin/mvn", "second", 0755); err != nil {
				t.Fatal(err)
			}
			check("second", "3.9.2")
			if err := root.WriteFile(target+"/"+toolReceiptFile, []byte("broken"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := install("bin/mvn", "third", 0755); err == nil {
				t.Fatal("overwrote unknown installation")
			}
			if b, e := root.ReadFile(target + "/bin/mvn"); e != nil || string(b) != "second" {
				t.Fatal("existing tree changed")
			}
		})
	}
}

func TestToolArchiveWriteBudget(t *testing.T) {
	var out bytes.Buffer
	used := toolExtractLimit - 4
	writer := toolLimitWriter{file: &out, used: &used}
	if _, err := writer.Write([]byte("ab")); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write([]byte("cde")); err == nil || out.String() != "ab" || used != toolExtractLimit-2 {
		t.Fatal("passed budget")
	}
	if _, err := writer.Write([]byte("cd")); err != nil || used != toolExtractLimit {
		t.Fatal(err)
	}
	if _, err := writer.Write([]byte("e")); err == nil || out.String() != "abcd" {
		t.Fatal("wrote extra byte")
	}
	for _, bad := range []string{"sdk/.wscompute-tool.json", "sdk/.wscompute-tool.json/nested", "sdk/" + strings.Repeat("a", 4093), "sdk\\dir\\file"} {
		if _, ok := archiveMember(bad, "sdk"); ok {
			t.Errorf("accepted %q", bad)
		}
	}
}
