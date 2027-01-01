package cmdguard

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestCompoundVeto(t *testing.T) {
	for _, fragment := range []string{";", "&", "|", ">", "<", "$(", "`", "\n", "\r", "\x00",
		"IeX", "Invoke-Expression", "-EncodedCommand", "-enc", "i\"e\"x", "-en'c'"} {
		t.Run(fragment, func(t *testing.T) {
			_, err := Authorize(t.TempDir(), "git status "+fragment)
			if !errors.Is(err, ErrCompoundCommand) {
				t.Fatalf("expected compound veto, got %v", err)
			}
		})
	}
}

func TestQuoteSplitting(t *testing.T) {
	got, err := Split(`program "hello world" 'C:\work tree' "" escaped\ space a\"b ab"cd"`)
	want := []string{"program", "hello world", `C:\work tree`, "", "escaped space", `a"b`, "abcd"}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("split = %q, %v", got, err)
	}
	if _, err := Split(`program "unfinished`); !errors.Is(err, ErrSyntax) {
		t.Fatal(err)
	}
}

func TestDefaultAndLocalPolicy(t *testing.T) {
	dir := t.TempDir()
	for _, cmd := range []string{"git status --short", "git diff --stat", "git log --oneline -5", "go version", "python --version", "node --version", "ls -l", "dir"} {
		if _, err := Authorize(dir, cmd); err != nil {
			t.Errorf("%q: %v", cmd, err)
		}
	}
	for _, cmd := range []string{"git status-extra", "git fetch", "git log --output=out", "git diff --ext-diff", "go test -v ./...", "go test -exec=program", `"C:\git.exe" status`, "test.cmd"} {
		if _, err := Authorize(dir, cmd); !errors.Is(err, ErrPrefixDenied) {
			t.Errorf("%q: expected prefix denial, got %v", cmd, err)
		}
	}
	policy := filepath.Join(dir, "cmd-policy.json")
	if err := os.WriteFile(policy, []byte(`{"prefixes":["mytool 'report status'"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Authorize(dir, `mytool "report status" --short`); err != nil {
		t.Fatal(err)
	}
	if _, err := Authorize(dir, "git status"); !errors.Is(err, ErrPrefixDenied) {
		t.Fatal(err)
	}
	if err := os.WriteFile(policy, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Authorize(dir, "git status"); err == nil {
		t.Fatal("invalid policy must fail closed")
	}
}
