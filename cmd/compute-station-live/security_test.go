package main

import (
	"testing"
)

func TestIsGitControlPath(t *testing.T) {
	for _, p := range []string{".git/config", "sub/.GIT/hooks/pre-commit", `.git\HEAD`, ".gitattributes", "a/b/.gitmodules"} {
		if !isGitControlPath(p) {
			t.Errorf("expected %q to be blocked as git control path", p)
		}
	}
	for _, p := range []string{"readme.md", "src/main.go", ".gitignore", "docs/git-notes.txt"} {
		if isGitControlPath(p) {
			t.Errorf("unexpected block on normal path %q", p)
		}
	}
}
