//go:build windows

package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestD30ExamplesAndCredentials(t *testing.T) {
	if os.Getenv("D30_SANDBOX_TEST") != "1" {
		t.Skip("synthetic runtime required")
	}
	root := t.TempDir()
	cred := filepath.Join(root, "mock-credentials")
	if e := os.Mkdir(cred, 0700); e != nil {
		t.Fatal(e)
	}
	for _, name := range []string{"station_ed25519", "Cookies", "oauth.json", "api-key"} {
		if e := os.WriteFile(filepath.Join(cred, name), []byte("SYNTHETIC"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	for _, name := range []string{"aggregate", "backtest", "batch", "creds"} {
		dir := t.TempDir()
		var src []byte
		if name == "creds" {
			src = []byte(fmt.Sprintf(`import os
for n in ['station_ed25519','Cookies','oauth.json','api-key']:
 for m in ['r','w']:
  try: open(os.path.join(%q,n),m)
  except PermissionError: continue
  raise AssertionError(n)
print("8 denials")`, cred))
		} else {
			var e error
			src, e = os.ReadFile(filepath.Join("..", "..", "..", "examples", name+".py"))
			if e != nil {
				t.Fatal(e)
			}
		}
		file := filepath.Join(dir, "main.py")
		if e := os.WriteFile(file, src, 0600); e != nil {
			t.Fatal(e)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		var out, stderr bytes.Buffer
		_, e := sandboxRunWithPolicy(ctx, "python", dir, file, `D:\DevCache\D30Lab\runtime`, &out, &stderr, false)
		cancel()
		if e != nil || strings.TrimSpace(out.String()) == "" {
			t.Fatal(name, e, stderr.String())
		}
		t.Log(name, strings.TrimSpace(out.String()))
	}
}
