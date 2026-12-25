package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCleanupCodexHooksRefusesSymlinkedProjectCodex(t *testing.T) {
	proj := t.TempDir()
	outside := t.TempDir()
	cfg := `{
  "hooks": {
    "SessionStart": [
      {"matcher":"startup","hooks":[{"type":"command","command":"context-mode hook codex sessionstart"}]}
    ]
  }
}`
	hooksPath := filepath.Join(outside, "hooks.json")
	if err := os.WriteFile(hooksPath, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(proj, ".codex")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	oldWd, _ := os.Getwd()
	if err := os.Chdir(proj); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(oldWd)

	cleanupCodexContextModeHooks()
	raw, err := os.ReadFile(hooksPath)
	if err != nil {
		t.Fatalf("hooks.json outside project removed through symlinked .codex: %v", err)
	}
	if string(raw) != cfg {
		t.Fatalf("hooks.json outside project rewritten through symlinked .codex:\n%s", raw)
	}
}

func TestCleanupWorkspaceCodexMcpRefusesSymlinkedProjectCodex(t *testing.T) {
	proj := t.TempDir()
	outside := t.TempDir()
	cfg := "[mcp_servers.context-mode]\ncommand = \"context-mode\"\n"
	configPath := filepath.Join(outside, "config.toml")
	if err := os.WriteFile(configPath, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(proj, ".codex")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	oldWd, _ := os.Getwd()
	if err := os.Chdir(proj); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(oldWd)

	cleanupWorkspaceCodexContextModeMcp(filepath.Join(proj, "active-codex-home"), true)
	raw, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "mcp_servers.context-mode") {
		t.Fatalf("config.toml outside project rewritten through symlinked .codex:\n%s", raw)
	}
}

func TestEnsureProjectmemProjectRefusesSymlinkedProjectmem(t *testing.T) {
	t.Skip("projectmem excluded in this fork")
}
