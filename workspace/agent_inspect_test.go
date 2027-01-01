package workspace

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeAgentFixture(t *testing.T, root, rel string, data []byte, mode os.FileMode) string {
	t.Helper()
	name := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, data, mode); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestInspectAgentTreeClassifiesConfiguredCommands(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home", "ws01")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	config := strings.Join([]string{
		"codex|@openai/codex|1|codex|check",
		"claude|@anthropic-ai/claude-code|1|claude|check",
		"grok|grok-cli|1|grok|check",
		"antigravity|native:antigravity|1|agy|check",
	}, "\n")
	writeAgentFixture(t, root, "home/ws01/.npm-global/lib/node_modules/@openai/codex/package.json", []byte(`{"version":"1.2.3"}`), 0o600)
	writeAgentFixture(t, root, "home/ws01/.npm-global/lib/node_modules/@openai/codex/bin/codex", []byte("codex"), 0o755)
	writeAgentFixture(t, root, "home/ws01/.npm-global/lib/node_modules/@anthropic-ai/claude-code/package.json", []byte(`{"version":"2.0.0"}`), 0o600)
	writeAgentFixture(t, root, "home/ws01/.npm-global/lib/node_modules/@anthropic-ai/claude-code/bin/claude", []byte("small"), 0o755)
	writeAgentFixture(t, root, "home/ws01/.npm-global/lib/node_modules/grok-cli/package.json", []byte(`{"version":"3.0.0"}`), 0o600)
	writeAgentFixture(t, root, "home/ws01/.npm-global/lib/node_modules/grok-cli/placeholder", []byte("package exists"), 0o600)
	writeAgentFixture(t, root, "home/ws01/.local/bin/agy", make([]byte, 1024*1024), 0o755)
	writeAgentFixture(t, root, "home/ws01/.npm-global/bin/codex", []byte("codex"), 0o755)
	writeAgentFixture(t, root, "home/ws01/.npm-global/bin/claude", []byte("small"), 0o755)
	got, err := InspectAgentTree(AgentTreeRequest{Root: root, Home: "home/ws01", Config: config, SetupVersion: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Agents) != 4 {
		t.Fatalf("agents=%+v", got.Agents)
	}
	if got.Agents[0].State != "ok" || got.Agents[0].Version == nil || *got.Agents[0].Version != "1.2.3" {
		t.Fatalf("codex=%+v", got.Agents[0])
	}
	if got.Agents[1].State != "broken" {
		t.Fatalf("claude=%+v", got.Agents[1])
	}
	if got.Agents[2].State != "broken" {
		t.Fatalf("grok=%+v", got.Agents[2])
	}
	if got.Agents[3].State != "ok" {
		t.Fatalf("antigravity=%+v", got.Agents[3])
	}
}

func TestInspectAgentTreeRejectsSymlinkHomeAndOwnerMismatch(t *testing.T) {
	root := t.TempDir()
	actual := filepath.Join(root, "real")
	if err := os.MkdirAll(actual, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "home-link")
	if err := os.Symlink(actual, link); err == nil {
		if _, err := InspectAgentTree(AgentTreeRequest{Root: root, Home: "home-link", SetupVersion: 1}); err == nil {
			t.Fatal("symlink home accepted")
		}
	}
	home := filepath.Join(root, "home", "ws01")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	writeAgentFixture(t, root, "home/ws01/.npm-global/lib/node_modules/codex/package.json", []byte(`{"version":"1.0.0"}`), 0o600)
	writeAgentFixture(t, root, "home/ws01/.npm-global/lib/node_modules/codex/bin/codex", []byte("codex"), 0o755)
	writeAgentFixture(t, root, "home/ws01/.npm-global/bin/codex", []byte("codex"), 0o755)
	got, err := InspectAgentTree(AgentTreeRequest{Root: root, Home: "home/ws01", SetupVersion: 1, Config: "codex|codex|1|codex|check", Owner: func(os.FileInfo) bool { return false }})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Agents) == 0 || got.Agents[0].State != "broken" {
		t.Fatalf("owner mismatch=%+v", got.Agents)
	}
}

func TestInspectAgentTreeMarksRetiredPackageBroken(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home", "ws01")
	if err := os.MkdirAll(filepath.Join(home, ".npm-global", "lib", "node_modules", ".codex-ABCDEFGH"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := InspectAgentTree(AgentTreeRequest{Root: root, Home: "home/ws01", SetupVersion: 1, Config: "codex|codex|1|codex|check"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Agents) == 0 || got.Agents[0].State != "broken" {
		t.Fatalf("retired package=%+v", got.Agents)
	}
}

func TestInspectAgentTreeUsesVersionFileOnlyWhenNativeFileMatches(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home", "ws01")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	name := writeAgentFixture(t, root, "home/ws01/.local/bin/agy", make([]byte, 1024*1024), 0o755)
	info, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	versions, _ := json.Marshal(map[string]any{
		"checkedAt": int64(1234),
		"latest":    map[string]string{"antigravity": "9.9.9"},
		"native": map[string]any{"antigravity": map[string]any{
			"version": "1.2.3", "size": info.Size(), "mtime": info.ModTime().Unix(),
		}},
	})
	writeAgentFixture(t, root, "home/ws01/.config/workspace/agent-versions.json", versions, 0o600)
	got, err := InspectAgentTree(AgentTreeRequest{Root: root, Home: "home/ws01", SetupVersion: 1, Config: "antigravity|native:antigravity|1|agy|check"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Agents) != 4 || got.Agents[3].State != "ok" || got.Agents[3].Version == nil || *got.Agents[3].Version != "1.2.3" || got.Agents[3].CheckedAt != 1234 || got.Agents[3].Latest != "9.9.9" {
		t.Fatalf("version snapshot=%+v", got.Agents)
	}
	versions = []byte(`{"checkedAt":1234,"native":{"antigravity":{"version":"1.2.3","size":1,"mtime":1}}}`)
	writeAgentFixture(t, root, "home/ws01/.config/workspace/agent-versions.json", versions, 0o600)
	got, err = InspectAgentTree(AgentTreeRequest{Root: root, Home: "home/ws01", SetupVersion: 1, Config: "antigravity|native:antigravity|1|agy|check"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Agents[3].Version != nil {
		t.Fatalf("stale native version accepted: %+v", got.Agents[3])
	}
}
