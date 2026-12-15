package headroom

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/HoangP8/tokless/internal/core"
	"github.com/HoangP8/tokless/internal/util"
)

func TestHeadroomInstallArgsAndNativeRisk(t *testing.T) {
	if got, want := headroomPythonInstallArgs(), []string{"python", "install", "3.13"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Python install args = %v, want %v", got, want)
	}
	if got, want := headroomInstallArgs(false), []string{"tool", "install", "--python", "3.13", "--with", "opentelemetry-api<1.46", "headroom-ai[proxy,code]"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("install args = %v, want %v", got, want)
	}
	if got, want := headroomInstallArgs(true), []string{"tool", "install", "--upgrade", "--force", "--python", "3.13", "--with", "opentelemetry-api<1.46", "headroom-ai[proxy,code]"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("upgrade args = %v, want %v", got, want)
	}
	if got, want := headroomInstallArgs(true, "--no-build"), []string{"tool", "install", "--upgrade", "--force", "--no-build", "--python", "3.13", "--with", "opentelemetry-api<1.46", "headroom-ai[proxy,code]"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("no-build upgrade args = %v want %v", got, want)
	}
	if !headroomNativeBuildRiskFor("windows", "amd64") || !headroomNativeBuildRiskFor("darwin", "amd64") || headroomNativeBuildRiskFor("darwin", "arm64") || headroomNativeBuildRiskFor("linux", "amd64") {
		t.Fatal("native build risk classification is incorrect")
	}
}

func TestHeadroomUVBootstrapCmdAllOS(t *testing.T) {
	cmd, args, err := headroomUVBootstrapCmd(true, false, false)
	if err != nil || cmd != "powershell" {
		t.Fatalf("windows = %q %v err=%v", cmd, args, err)
	}
	joined := strings.Join(args, " ")
	for _, want := range []string{"-NoProfile", "-ExecutionPolicy", "Bypass", "install.ps1"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("windows args missing %q: %v", want, args)
		}
	}
	// UV_INSTALL_DIR comes from process env, not the PS one-liner.
	if strings.Contains(joined, "TOKLESS_HEADROOM_UV") || strings.Contains(joined, "$env:UV_INSTALL_DIR") {
		t.Fatalf("windows must not re-set UV_INSTALL_DIR in script: %v", args)
	}

	cmd, args, err = headroomUVBootstrapCmd(false, true, true)
	if err != nil || cmd != "sh" || !strings.Contains(strings.Join(args, " "), "curl -LsSf") {
		t.Fatalf("unix curl preferred = %q %v err=%v", cmd, args, err)
	}
	cmd, args, err = headroomUVBootstrapCmd(false, false, true)
	if err != nil || cmd != "sh" || !strings.Contains(strings.Join(args, " "), "wget -qO-") {
		t.Fatalf("unix wget fallback = %q %v err=%v", cmd, args, err)
	}
	if _, _, err := headroomUVBootstrapCmd(false, false, false); err == nil || !strings.Contains(err.Error(), "curl or wget") {
		t.Fatalf("unix neither = %v", err)
	}
}

func TestHeadroomUVBootstrapEnvPinsInstallDir(t *testing.T) {
	home := t.TempDir()
	util.SetHomeOverride(home)
	t.Cleanup(func() { util.SetHomeOverride("") })
	p := util.HeadroomPathsResolved()
	env := util.HeadroomUVBootstrapEnv()
	wantInstall := "UV_INSTALL_DIR=" + filepath.Dir(p.UV)
	wantNoPath := "UV_NO_MODIFY_PATH=1"
	var gotInstall, gotNoPath bool
	for _, e := range env {
		if e == wantInstall {
			gotInstall = true
		}
		if e == wantNoPath {
			gotNoPath = true
		}
	}
	if !gotInstall || !gotNoPath {
		t.Fatalf("bootstrap env = %v want %q and %q", env, wantInstall, wantNoPath)
	}
}

func TestHeadroomInstallUsesManagedUVState(t *testing.T) {
	home := t.TempDir()
	util.SetHomeOverride(home)
	t.Setenv("TOKLESS_TEST", "")
	t.Cleanup(func() { util.SetHomeOverride("") })
	p := util.HeadroomPathsResolved()
	if err := os.MkdirAll(filepath.Dir(p.UV), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.UV, []byte("managed uv"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := runHeadroom
	t.Cleanup(func() { runHeadroom = old })
	oldProbe := proxyLiveZProbe
	proxyLiveZProbe = func(time.Duration) bool { return false }
	t.Cleanup(func() { proxyLiveZProbe = oldProbe })
	var calls [][]string
	runHeadroom = func(command string, args, env []string, ctx context.Context) util.ExecResult {
		calls = append(calls, append([]string{command}, args...))
		if command == util.HeadroomBin() {
			if reflect.DeepEqual(args, []string{"--version"}) {
				return util.ExecResult{}
			}
			return util.ExecResult{Code: 1, Stderr: "unexpected bin args"}
		}
		if command != p.UV {
			return util.ExecResult{Code: 1, Stderr: "unexpected uv"}
		}
		for _, item := range util.HeadroomEnv() {
			if !containsString(env, item) {
				return util.ExecResult{Code: 1, Stderr: "missing managed env"}
			}
		}
		if reflect.DeepEqual(args, headroomInstallArgs(false)) || reflect.DeepEqual(args, headroomInstallArgs(true)) {
			if err := os.MkdirAll(filepath.Dir(util.HeadroomBin()), 0o755); err != nil {
				return util.ExecResult{Code: 1, Stderr: err.Error()}
			}
			if err := os.WriteFile(util.HeadroomBin(), []byte("headroom"), 0o755); err != nil {
				return util.ExecResult{Code: 1, Stderr: err.Error()}
			}
		}
		return util.ExecResult{}
	}
	if ok, err := EnsureInstalled(core.RunOpts{}); err != nil || !ok {
		t.Fatalf("install = %v, %v", ok, err)
	}
	if len(calls) != 4 || !reflect.DeepEqual(calls[0], []string{p.UV, "--version"}) || !reflect.DeepEqual(calls[1], append([]string{p.UV}, headroomPythonInstallArgs()...)) || !reflect.DeepEqual(calls[2], append([]string{p.UV}, headroomInstallArgs(false)...)) {
		t.Fatalf("install call = %v", calls)
	}
	if ok, err := EnsureInstalled(core.RunOpts{Upgrade: true}); err != nil || !ok {
		t.Fatalf("upgrade = %v, %v", ok, err)
	}
	if len(calls) != 8 || !reflect.DeepEqual(calls[6], append([]string{p.UV}, headroomInstallArgs(true)...)) {
		t.Fatalf("upgrade calls = %v", calls)
	}
}

func TestHeadroomVersionProbeRequiresWorkingBinary(t *testing.T) {
	util.SetHomeOverride(t.TempDir())
	t.Cleanup(func() { util.SetHomeOverride("") })
	old := runHeadroom
	t.Cleanup(func() { runHeadroom = old })
	oldProbe := proxyLiveZProbe
	proxyLiveZProbe = func(time.Duration) bool { return false }
	t.Cleanup(func() { proxyLiveZProbe = oldProbe })
	runHeadroom = func(string, []string, []string, context.Context) util.ExecResult {
		return util.ExecResult{Code: 127, Stderr: "bad entry point"}
	}
	if err := headroomVersionProbe(); err == nil || !strings.Contains(err.Error(), "executable verification") {
		t.Fatalf("immediate failure = %v", err)
	}
	runHeadroom = func(_ string, _ []string, _ []string, _ context.Context) util.ExecResult {
		return util.ExecResult{}
	}
	if err := headroomVersionProbe(); err != nil {
		t.Fatalf("version probe = %v", err)
	}
}

func TestHeadroomVersionProbeSkipsSpawnWithMetadata(t *testing.T) {
	home := t.TempDir()
	util.SetHomeOverride(home)
	t.Cleanup(func() { util.SetHomeOverride("") })
	if runtime.GOOS == "windows" {
		t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
	}
	dist := filepath.Join(util.HeadroomPathsResolved().Tools, "headroom-ai", "lib", "python3.13", "site-packages", "headroom_ai-0.35.0.dist-info")
	if err := os.MkdirAll(dist, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dist, "METADATA"), []byte("Version: 0.35.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	spawns := 0
	old := runHeadroom
	t.Cleanup(func() { runHeadroom = old })
	oldProbe := proxyLiveZProbe
	proxyLiveZProbe = func(time.Duration) bool { return false }
	t.Cleanup(func() { proxyLiveZProbe = oldProbe })
	runHeadroom = func(string, []string, []string, context.Context) util.ExecResult {
		spawns++
		return util.ExecResult{Code: 127, Stderr: "must not run"}
	}
	if err := headroomVersionProbe(); err != nil {
		t.Fatalf("metadata fast path = %v", err)
	}
	if spawns != 0 {
		t.Fatalf("spawns = %d, want 0", spawns)
	}
}

func TestHeadroomFailedUpgradeKeepsManagedExecutable(t *testing.T) {
	home := t.TempDir()
	util.SetHomeOverride(home)
	t.Setenv("TOKLESS_TEST", "")
	t.Cleanup(func() { util.SetHomeOverride("") })
	p := util.HeadroomPathsResolved()
	if err := os.MkdirAll(filepath.Dir(p.UV), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.UV, []byte("managed uv"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(util.HeadroomBin()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(util.HeadroomBin(), []byte("working"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := runHeadroom
	t.Cleanup(func() { runHeadroom = old })
	oldProbe := proxyLiveZProbe
	proxyLiveZProbe = func(time.Duration) bool { return false }
	t.Cleanup(func() { proxyLiveZProbe = oldProbe })
	upgradeCalled, noBuildCalled := false, false
	runHeadroom = func(_ string, args, _ []string, _ context.Context) util.ExecResult {
		if reflect.DeepEqual(args, []string{"--version"}) {
			return util.ExecResult{}
		}
		if reflect.DeepEqual(args, headroomPythonInstallArgs()) {
			return util.ExecResult{}
		}
		if reflect.DeepEqual(args, headroomInstallArgs(true)) {
			upgradeCalled = true
			return util.ExecResult{Code: 1, Stderr: "build failed"}
		}
		if reflect.DeepEqual(args, headroomInstallArgs(true, "--no-build")) {
			noBuildCalled = true
			return util.ExecResult{Code: 1, Stderr: "no wheel"}
		}
		t.Fatalf("unexpected Headroom call args: %v", args)
		return util.ExecResult{Code: 1, Stderr: "build failed"}
	}
	if ok, err := EnsureInstalled(core.RunOpts{Upgrade: true}); err == nil || ok || !strings.Contains(err.Error(), "package install failed: build failed") {
		t.Fatalf("failed upgrade = %v, %v", ok, err)
	}
	if !upgradeCalled {
		t.Fatal("upgrade call was not made")
	}
	if !noBuildCalled {
		t.Fatal("prebuilt-wheel retry was not made")
	}
	if got, err := os.ReadFile(util.HeadroomBin()); err != nil || string(got) != "working" {
		t.Fatalf("existing executable changed: %q, %v", got, err)
	}
}

func TestHeadroomFailureIncludesRemediation(t *testing.T) {
	home := t.TempDir()
	util.SetHomeOverride(home)
	t.Cleanup(func() { util.SetHomeOverride("") })

	err := headroomFailureFor("package install", util.ExecResult{Code: 1, Stderr: "first detail\nsecond detail"}, true)
	got := err.Error()
	if !strings.Contains(got, "headroom package install failed: first detail") {
		t.Fatalf("failure detail = %q", got)
	}
	if !strings.Contains(got, "Rust/native toolchain may be required on this platform") {
		t.Fatalf("native warning missing: %q", got)
	}
	if !strings.Contains(got, "re-run: tokless update --tools headroom") {
		t.Fatalf("re-run remediation missing: %q", got)
	}
	// A bare uv command installs outside the Tokless-managed dirs (#63).
	if strings.Contains(got, "tool install") {
		t.Fatalf("remediation must not suggest an unmanaged uv install: %q", got)
	}
}

// A dependency without a wheel for the platform fails the default install when
// no Rust toolchain exists; the prebuilt-wheel retry must rescue it (#63).
func TestHeadroomInstallFallsBackToPrebuiltWheels(t *testing.T) {
	for _, upgrade := range []bool{false, true} {
		t.Run(fmt.Sprintf("upgrade=%v", upgrade), func(t *testing.T) {
			home := t.TempDir()
			util.SetHomeOverride(home)
			t.Setenv("TOKLESS_TEST", "")
			t.Cleanup(func() { util.SetHomeOverride("") })
			oldProbe := proxyLiveZProbe
			proxyLiveZProbe = func(time.Duration) bool { return false }
			t.Cleanup(func() { proxyLiveZProbe = oldProbe })
			p := util.HeadroomPathsResolved()
			if err := os.MkdirAll(filepath.Dir(p.UV), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p.UV, []byte("managed uv"), 0o755); err != nil {
				t.Fatal(err)
			}
			old := runHeadroom
			t.Cleanup(func() { runHeadroom = old })
			var installs [][]string
			runHeadroom = func(command string, args, env []string, _ context.Context) util.ExecResult {
				if len(args) < 2 || args[0] != "tool" || args[1] != "install" {
					return util.ExecResult{}
				}
				installs = append(installs, args)
				for _, item := range util.HeadroomEnv() {
					if !containsString(env, item) {
						return util.ExecResult{Code: 1, Stderr: "missing managed env"}
					}
				}
				if !containsString(args, "--no-build") {
					return util.ExecResult{Code: 1, Stderr: "failed to build `tokenizers`: cargo not found"}
				}
				if err := os.MkdirAll(filepath.Dir(util.HeadroomBin()), 0o755); err != nil {
					return util.ExecResult{Code: 1, Stderr: err.Error()}
				}
				if err := os.WriteFile(util.HeadroomBin(), []byte("headroom"), 0o755); err != nil {
					return util.ExecResult{Code: 1, Stderr: err.Error()}
				}
				return util.ExecResult{}
			}
			if ok, err := EnsureInstalled(core.RunOpts{Upgrade: upgrade}); err != nil || !ok {
				t.Fatalf("install = %v, %v", ok, err)
			}
			want := [][]string{headroomInstallArgs(upgrade), headroomInstallArgs(upgrade, "--no-build")}
			if !reflect.DeepEqual(installs, want) {
				t.Fatalf("install calls = %v want %v", installs, want)
			}
			if !util.HeadroomInstalled() {
				t.Fatal("managed executable missing after fallback")
			}
		})
	}
}

func TestHeadroomEnsureInstalledWhenProxyRunningSkipsUpgradeOnFileLock(t *testing.T) {
	home := t.TempDir()
	util.SetHomeOverride(home)
	t.Cleanup(func() { util.SetHomeOverride("") })
	t.Setenv("TOKLESS_TEST", "")
	oldProbe := proxyLiveZProbe
	proxyLiveZProbe = func(time.Duration) bool { return true }
	t.Cleanup(func() { proxyLiveZProbe = oldProbe })

	oldStop := stopProxyFunc
	oldStart := startProxyFunc
	t.Cleanup(func() {
		stopProxyFunc = oldStop
		startProxyFunc = oldStart
	})
	stopProxyFunc = func() error { return nil }
	startProxyFunc = func() error { return nil }

	oldRun := runHeadroom
	t.Cleanup(func() { runHeadroom = oldRun })
	runHeadroom = func(cmd string, args, env []string, ctx context.Context) util.ExecResult {
		return util.ExecResult{Code: 0}
	}

	p := util.HeadroomPathsResolved()
	_ = util.EnsureDir(filepath.Dir(p.UV))
	_ = os.WriteFile(p.UV, []byte("uv"), 0o755)
	_ = util.EnsureDir(filepath.Dir(util.HeadroomBin()))
	_ = os.WriteFile(util.HeadroomBin(), []byte("headroom"), 0o755)

	ok, err := EnsureInstalled(core.RunOpts{Upgrade: true})
	if err != nil || !ok {
		t.Fatalf("expected install success when proxy is already running, got ok=%v, err=%v", ok, err)
	}
}

func TestHeadroomEnsureInstalledUpgradePropagatesRestartFailure(t *testing.T) {
	home := t.TempDir()
	util.SetHomeOverride(home)
	t.Cleanup(func() { util.SetHomeOverride("") })
	t.Setenv("TOKLESS_TEST", "")

	oldProbe := proxyLiveZProbe
	proxyLiveZProbe = func(time.Duration) bool { return true }
	t.Cleanup(func() { proxyLiveZProbe = oldProbe })

	oldRun := runHeadroom
	t.Cleanup(func() { runHeadroom = oldRun })
	runHeadroom = func(cmd string, args, env []string, ctx context.Context) util.ExecResult {
		return util.ExecResult{Code: 0}
	}

	oldStop := stopProxyFunc
	oldStart := startProxyFunc
	t.Cleanup(func() {
		stopProxyFunc = oldStop
		startProxyFunc = oldStart
	})

	stopProxyFunc = func() error { return errors.New("simulated stop error") }
	startProxyFunc = func() error { return errors.New("simulated restart failure") }

	p := util.HeadroomPathsResolved()
	_ = util.EnsureDir(filepath.Dir(p.UV))
	_ = os.WriteFile(p.UV, []byte("uv"), 0o755)
	_ = util.EnsureDir(filepath.Dir(util.HeadroomBin()))
	_ = os.WriteFile(util.HeadroomBin(), []byte("headroom"), 0o755)

	ok, err := EnsureInstalled(core.RunOpts{Upgrade: true})
	if ok || err == nil || !strings.Contains(err.Error(), "simulated restart failure") {
		t.Fatalf("expected error with restart failure, got ok=%v, err=%v", ok, err)
	}
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

// uv prints "Resolved N packages" first; the real failure comes later (#63).
func TestHeadroomFailureReportsRealUVError(t *testing.T) {
	stderr := "Resolved 99 packages in 508ms\n  × Failed to build `cryptography==50.0.2`\n  ╰─▶ cargo not found\n"
	got := headroomFailureFor("package install", util.ExecResult{Code: 1, Stderr: stderr}, false).Error()
	if !strings.Contains(got, "× Failed to build `cryptography==50.0.2`") || strings.Contains(got, "Resolved 99") {
		t.Fatalf("real uv error not surfaced: %q", got)
	}
	got = headroomFailureFor("package install", util.ExecResult{Code: 1, Stderr: "no marker\nsecond"}, false).Error()
	if !strings.Contains(got, "failed: no marker") {
		t.Fatalf("first-line fallback broken: %q", got)
	}
}

// When the default install works, there is no retry (#63).
func TestHeadroomInstallSucceedsWithoutRetry(t *testing.T) {
	home := t.TempDir()
	util.SetHomeOverride(home)
	t.Setenv("TOKLESS_TEST", "")
	t.Cleanup(func() { util.SetHomeOverride("") })
	p := util.HeadroomPathsResolved()
	if err := os.MkdirAll(filepath.Dir(p.UV), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.UV, []byte("managed uv"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := runHeadroom
	t.Cleanup(func() { runHeadroom = old })
	installs := 0
	runHeadroom = func(_ string, args, _ []string, _ context.Context) util.ExecResult {
		if len(args) >= 2 && args[0] == "tool" && args[1] == "install" {
			installs++
			if containsString(args, "--no-build") {
				t.Fatalf("unexpected --no-build: %v", args)
			}
			_ = os.MkdirAll(filepath.Dir(util.HeadroomBin()), 0o755)
			_ = os.WriteFile(util.HeadroomBin(), []byte("headroom"), 0o755)
		}
		return util.ExecResult{}
	}
	if ok, err := EnsureInstalled(core.RunOpts{}); err != nil || !ok {
		t.Fatalf("install = %v, %v", ok, err)
	}
	if installs != 1 {
		t.Fatalf("install calls = %d, want 1", installs)
	}
}

func TestHeadroomCodeExtraInstalled(t *testing.T) {
	home := t.TempDir()
	util.SetHomeOverride(home)
	t.Cleanup(func() { util.SetHomeOverride("") })

	if CodeExtraInstalled() {
		t.Fatal("expected false when tree_sitter is missing")
	}

	winDir := filepath.Join(util.HeadroomPathsResolved().Tools, "headroom-ai", "Lib", "site-packages", "tree_sitter")
	if err := os.MkdirAll(winDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if !CodeExtraInstalled() {
		t.Fatal("expected true when Windows tree_sitter dir exists")
	}
	if err := os.RemoveAll(winDir); err != nil {
		t.Fatal(err)
	}

	posixDir := filepath.Join(util.HeadroomPathsResolved().Tools, "headroom-ai", "lib", "python3.13", "site-packages", "tree_sitter")
	if err := os.MkdirAll(posixDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if !CodeExtraInstalled() {
		t.Fatal("expected true when POSIX tree_sitter dir exists")
	}
}

func TestEnsureInstalledUpgradeReinstallsWhenCodeExtraMissing(t *testing.T) {
	home := t.TempDir()
	util.SetHomeOverride(home)
	t.Cleanup(func() { util.SetHomeOverride("") })
	t.Setenv("TOKLESS_TEST", "")
	t.Setenv("PATH", "")

	// Fake installed headroom binary + dist-info version 0.46.0 matching latest.
	selfExe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	selfBytes, err := os.ReadFile(selfExe)
	if err != nil {
		t.Fatal(err)
	}
	bin := util.HeadroomPathsResolved().Bin
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, selfBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	meta := filepath.Join(util.HeadroomPathsResolved().Tools, "headroom-ai", "Lib", "site-packages", "headroom_ai-0.46.0.dist-info", "METADATA")
	if err := os.MkdirAll(filepath.Dir(meta), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(meta, []byte("Name: headroom-ai\nVersion: 0.46.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	uvBin := util.HeadroomPathsResolved().UV
	if err := os.MkdirAll(filepath.Dir(uvBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(uvBin, selfBytes, 0o755); err != nil {
		t.Fatal(err)
	}

	origRun, origProbe, origInstalled, origStop, origStart, origCode := runHeadroom, headroomVersionProbe, headroomInstalledCheck, stopProxyFunc, startProxyFunc, headroomCodeExtraCheck
	t.Cleanup(func() {
		runHeadroom, headroomVersionProbe, headroomInstalledCheck, stopProxyFunc, startProxyFunc, headroomCodeExtraCheck = origRun, origProbe, origInstalled, origStop, origStart, origCode
	})
	headroomVersionProbe = func() error { return nil }
	headroomInstalledCheck = func() bool { return true }
	stopProxyFunc = func() error { return nil }
	startProxyFunc = func() error { return nil }

	toolInstalls := 0
	runHeadroom = func(_ string, args []string, _ []string, _ context.Context) util.ExecResult {
		if len(args) >= 2 && args[0] == "tool" && args[1] == "install" {
			toolInstalls++
		}
		return util.ExecResult{}
	}

	headroomCodeExtraCheck = func() bool { return false }
	if ok, err := EnsureInstalled(core.RunOpts{Upgrade: true}); err != nil || !ok {
		t.Fatalf("upgrade when [code] missing = %v, %v", ok, err)
	}
	if toolInstalls != 1 {
		t.Fatalf("expected 1 uv tool install when [code] missing, got %d", toolInstalls)
	}
}
