package main

import (
	"os"
	"path/filepath"
	"testing"
	"wscompute/internal/recoveredstation/fence"
	"wscompute/internal/recoveredstation/mcpauth"
)

func TestD30Junction(t *testing.T) {
	root := os.Getenv("D30_JUNCTION_TEST")
	if root == "" {
		t.Skip("opt-in synthetic junction fixture")
	}
	dir := filepath.Join(root, "mcp-auth")
	if resolved, e := filepath.EvalSymlinks(dir); e != nil || resolved == dir {
		t.Fatal("fixture missing")
	}
	if _, e := fence.Resolve(root, "mcp-auth/new.txt"); e == nil {
		t.Fatal("junction accepted")
	}
	if _, e := mcpauth.EnsureDir(root); e == nil {
		t.Fatal("linked MCP store accepted")
	}
}
