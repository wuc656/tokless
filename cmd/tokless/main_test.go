package main

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/HoangP8/tokless/internal/util"
)

func TestIsSessionBootArg(t *testing.T) {
	yes := [][]string{
		{"run-mcp", "claude", "codegraph"},
		{"rtk-hook", "codex"},
		{"rtk-hook", "copilot"},
		{"grok-hook", "session-start"},
		{"rtk", "hook", "cursor"},
		{"codex-perm", "codex"},
		{"agy-hook", "codegraph-index"},
		{"cursor-hook", "codegraph-index"},
		{"copilot-hook", "codegraph-index"},
		{"cursor-hook", "project-rules"},
	}
	for _, args := range yes {
		if !isSessionBootArg(args) {
			t.Errorf("isSessionBootArg(%v) = false, want true", args)
		}
	}

	no := [][]string{
		{"proxy", "up"},
		{"proxy", "down"},
		{"proxy", "status"},
		{"index"},
		{"doctor"},
		{"init"},
		{"update"},
		{"disable"},
		{"uninstall"},
		{"self-update"},
		{"version"},
		{"help"},
		{},
		{"rtk"},
		{"run-mcp"}, // dispatcher itself requires >=3 args; bare form is not a session boot
	}
	for _, args := range no {
		if isSessionBootArg(args) {
			t.Errorf("isSessionBootArg(%v) = true, want false", args)
		}
	}
}

func TestIsFastHookArg(t *testing.T) {
	yes := [][]string{
		{"rtk-hook", "agy"},
		{"rtk-hook", "codex"},
		{"rtk", "hook", "cursor"},
		{"codex-perm", "codex"},
	}
	for _, args := range yes {
		if !isFastHookArg(args) {
			t.Errorf("isFastHookArg(%v) = false, want true", args)
		}
	}

	no := [][]string{
		{"run-mcp", "claude", "codegraph"},
		{"agy-hook", "codegraph-index"},
		{"grok-hook", "session-start"},
		{"proxy", "up"},
		{"rtk-hook"},
		{"codex-perm"},
		{"rtk", "hook"},
	}
	for _, args := range no {
		if isFastHookArg(args) {
			t.Errorf("isFastHookArg(%v) = true, want false", args)
		}
	}
}

func TestParseArgsCapturesPositionals(t *testing.T) {
	cases := []struct {
		argv []string
		cmd  string
		args []string
		no   bool
		flag string
	}{
		{[]string{"proxy", "autostart", "off"}, "proxy", []string{"proxy", "autostart", "off"}, false, ""},
		{[]string{"autostart", "on", "--dry-run"}, "autostart", []string{"autostart", "on"}, false, ""},
		{[]string{"--no-autostart", "init"}, "init", []string{"init"}, true, ""},
		{[]string{"init", "--no-autostart"}, "init", []string{"init"}, true, ""},
		{[]string{"--dry-run", "update"}, "update", []string{"update"}, false, "dry-run"},
		{[]string{"--dry-run", "init"}, "init", []string{"init"}, false, "dry-run"},
		{[]string{"--add", "init"}, "init", []string{"init"}, false, "add"},
		{[]string{"--no-project", "init"}, "init", []string{"init"}, false, "no-project"},
		{[]string{"--no-self-update", "update"}, "update", []string{"update"}, false, "no-self-update"},
		{[]string{"--add=true", "init"}, "init", []string{"init"}, false, "add"},
	}
	for _, tc := range cases {
		p := parseArgs(tc.argv)
		if p.cmd != tc.cmd || !reflect.DeepEqual(p.args, tc.args) || p.bools["no-autostart"] != tc.no || (tc.flag != "" && !p.bools[tc.flag]) {
			t.Errorf("parseArgs(%v) = cmd %q args %v no-autostart %v", tc.argv, p.cmd, p.args, p.bools["no-autostart"])
		}
	}
}

func TestParseArgsBoolFlagValue(t *testing.T) {
	if p := parseArgs([]string{"--add=false"}); p.bools["add"] || p.flags["add"] != "" {
		t.Errorf("--add=false parsed as bools %v flags %v", p.bools, p.flags)
	}
	// A non-boolean value must be rejected, never fall back to the default (a real, non-dry run).
	for _, a := range []string{"--dry-run=yes", "--add=on", "--no-project=1x"} {
		if p := parseArgs([]string{a, "init"}); len(p.bad) != 1 || p.bools[a[2:strings.IndexByte(a, '=')]] {
			t.Errorf("parseArgs(%s) bad %v bools %v", a, p.bad, p.bools)
		}
	}
	if got := runProxyCli([]string{"status", "--dry-run=yes"}); got != 2 {
		t.Errorf("runProxyCli with --dry-run=yes = %d, want 2", got)
	}
}

func TestRunProxyCliAutostartRejectsBadArgs(t *testing.T) {
	for _, argv := range [][]string{{"autostart"}, {"autostart", "maybe"}, {"autostart", "on", "off"}} {
		if got := runProxyCli(argv); got != 2 {
			t.Errorf("runProxyCli(%v) = %d, want 2", argv, got)
		}
	}
}

func TestRtkHookAgyTriggersSessionBootWithoutRegistry(t *testing.T) {
	origArgs := os.Args
	origAsync := ensureSessionBootAsync
	origSync := ensureSessionBoot
	origRegAgents := registerAgents
	origRegTools := registerTools
	t.Cleanup(func() {
		os.Args = origArgs
		ensureSessionBootAsync = origAsync
		ensureSessionBoot = origSync
		registerAgents = origRegAgents
		registerTools = origRegTools
	})
	registerAgents = func() { t.Fatal("unexpected registerAgents on rtk-hook agy") }
	registerTools = func() { t.Fatal("unexpected registerTools on rtk-hook agy") }

	home := t.TempDir()
	util.SetHomeOverride(home)
	t.Cleanup(func() { util.SetHomeOverride("") })
	// Enable proxy routing in isolated home so ensureSessionBootAsync fires.
	if err := util.SetProxyRoutingEnabled(true); err != nil {
		t.Fatal(err)
	}

	asyncCalls := 0
	ensureSessionBootAsync = func() { asyncCalls++ }
	ensureSessionBoot = func() error { t.Fatal("unexpected sync ensureSessionBoot on rtk-hook agy"); return nil }

	os.Args = []string{"tokless", "rtk-hook", "agy"}
	if code := run(); code != 0 {
		t.Fatalf("run() = %d, want 0", code)
	}
	if asyncCalls != 1 {
		t.Fatalf("ensureSessionBootAsync calls = %d, want 1", asyncCalls)
	}
}
