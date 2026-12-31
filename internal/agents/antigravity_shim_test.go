package agents

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/HoangP8/tokless/internal/util"
)

func seedAntigravityBinary(t *testing.T) string {
	t.Helper()
	var bin string
	if util.IsWin {
		t.Setenv("LOCALAPPDATA", filepath.Join(util.Home(), "AppData", "Local"))
		bin = filepath.Join(os.Getenv("LOCALAPPDATA"), "agy", "bin", "agy.exe")
	} else {
		bin = filepath.Join(util.Home(), ".local", "bin", "agy")
	}
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("\x7fELFfake-agy"), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

func antigravityTestSettings(t *testing.T) string {
	t.Helper()
	base := filepath.Join(util.Home(), ".config")
	if util.IsWin {
		appdata := filepath.Join(util.Home(), "AppData", "Roaming")
		t.Setenv("APPDATA", appdata)
		base = appdata
	} else if goosForDetect == "darwin" {
		base = filepath.Join(util.Home(), "Library", "Application Support")
	}
	return filepath.Join(base, "Antigravity IDE", "User", "settings.json")
}

func TestAntigravityShimLifecycle(t *testing.T) {
	skipOnWindows(t)
	setTestHome(t)
	bin := seedAntigravityBinary(t)
	changed, err := installAntigravityShim()
	if err != nil || !changed || !AntigravityShimWired() {
		t.Fatalf("install: changed=%v wired=%v err=%v", changed, AntigravityShimWired(), err)
	}
	if changed, err = installAntigravityShim(); err != nil || changed {
		t.Fatalf("second install: changed=%v err=%v", changed, err)
	}
	if !removeAntigravityShim() {
		t.Fatal("remove failed")
	}
	raw, err := os.ReadFile(bin)
	if err != nil || string(raw) != "\x7fELFfake-agy" {
		t.Fatalf("real binary not restored: %q err=%v", raw, err)
	}
}

func TestAntigravityShimRefusesForeignWrapper(t *testing.T) {
	skipOnWindows(t)
	setTestHome(t)
	foreign := "#!/bin/sh\nexec /vendor/agy \"$@\"\n"
	target := seedAntigravityBinary(t)
	if util.IsWin {
		target = antigravityBinFile()
		foreign = "@echo off\r\ncall \"C:\\vendor\\agy.exe\" %*\r\n"
	}
	if err := os.WriteFile(target, []byte(foreign), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := installAntigravityShim(); err == nil {
		t.Fatal("foreign wrapper accepted")
	}
	raw, _ := os.ReadFile(target)
	if string(raw) != foreign {
		t.Fatal("foreign wrapper changed")
	}
}

func TestAntigravityShimRefusesForeignRealStash(t *testing.T) {
	skipOnWindows(t)
	setTestHome(t)
	seedAntigravityBinary(t)
	if err := os.WriteFile(antigravityRealBinFile(), []byte("foreign-stash"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := installAntigravityShim(); err == nil {
		t.Fatal("foreign real stash accepted")
	}
	real, _ := os.ReadFile(antigravityRealBinFile())
	if string(real) != "foreign-stash" {
		t.Fatal("foreign real stash changed")
	}
}

func TestAntigravityShimAdoptsUpgradedBinary(t *testing.T) {
	skipOnWindows(t)
	setTestHome(t)
	bin := seedAntigravityBinary(t)
	if _, err := installAntigravityShim(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("\x7fELFupgraded-agy"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := installAntigravityShim(); err != nil {
		t.Fatal(err)
	}
	real, _ := os.ReadFile(antigravityRealBinFile())
	if string(real) != "\x7fELFupgraded-agy" || !AntigravityShimWired() {
		t.Fatalf("upgrade not adopted: %q", real)
	}
}

func TestAntigravityShimRefusesForeignRealOnUpgrade(t *testing.T) {
	skipOnWindows(t)
	setTestHome(t)
	bin := seedAntigravityBinary(t)
	if _, err := installAntigravityShim(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(antigravityRealBinFile(), []byte("foreign-real"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("\x7fELFnew-vendor"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := installAntigravityShim(); err == nil {
		t.Fatal("foreign real was replaced")
	}
}

func TestAntigravityShimRoutesPlainCLI(t *testing.T) {
	// Runs the POSIX launcher directly; Windows launcher is a batch shim.
	skipOnWindows(t)
	setTestHome(t)
	bin := seedAntigravityBinary(t)
	if _, err := installAntigravityShim(); err != nil {
		t.Fatal(err)
	}
	ensure := filepath.Join(util.Home(), "ensure-proxy")
	if err := os.WriteFile(ensure, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	health := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer health.Close()
	real := "#!/bin/sh\nprintf '%s\\n%s\\n%s\\n' \"$GOOGLE_GEMINI_BASE_URL\" \"$CLOUD_CODE_URL\" \"$*\"\n"
	if err := os.WriteFile(antigravityRealBinFile(), []byte(real), 0o755); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(bin)
	lines := strings.Split(string(raw), "\n")
	for i, line := range lines {
		if strings.HasPrefix(line, "TOKLESS=") {
			lines[i] = "TOKLESS=" + util.ShQuote(ensure)
		}
		if strings.HasPrefix(line, "URL=") {
			lines[i] = "URL=" + util.ShQuote(health.URL)
		}
	}
	if err := os.WriteFile(bin, []byte(strings.Join(lines, "\n")), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(bin, "prompt", "with spaces").CombinedOutput()
	if err != nil {
		t.Fatalf("run: %v: %s", err, out)
	}
	want := health.URL + "\n" + health.URL + "\nprompt with spaces\n"
	if string(out) != want {
		t.Fatalf("output = %q, want %q", out, want)
	}
}

func TestAntigravityShimFailsClosed(t *testing.T) {
	skipOnWindows(t)
	setTestHome(t)
	bin := seedAntigravityBinary(t)
	if _, err := installAntigravityShim(); err != nil {
		t.Fatal(err)
	}
	ensure := filepath.Join(util.Home(), "ensure-proxy")
	if err := os.WriteFile(ensure, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	real := "#!/bin/sh\nprintf '%s\\n%s\\n%s\\n' \"$GOOGLE_GEMINI_BASE_URL\" \"$CLOUD_CODE_URL\" \"$*\"\n"
	if err := os.WriteFile(antigravityRealBinFile(), []byte(real), 0o755); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(bin)
	lines := strings.Split(string(raw), "\n")
	for i, line := range lines {
		if strings.HasPrefix(line, "TOKLESS=") {
			lines[i] = "TOKLESS=" + util.ShQuote(ensure)
		}
	}
	if err := os.WriteFile(bin, []byte(strings.Join(lines, "\n")), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(bin, "prompt").CombinedOutput()
	if err != nil {
		t.Fatalf("fail-open shim must fall back to direct endpoint: err=%v output=%s", err, out)
	}
	if !strings.Contains(string(out), antigravityDirectCloudCodeURL) {
		t.Fatalf("expected direct fallback URL %q in output:\n%s", antigravityDirectCloudCodeURL, out)
	}
}

func TestAntigravityIDEProxyLifecycle(t *testing.T) {
	setTestHome(t)
	settings := antigravityTestSettings(t)
	if err := os.MkdirAll(filepath.Dir(settings), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, []byte("{\n  \"editor.fontSize\": 14\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	changed, err := configureAntigravityIDE()
	if err != nil || !changed || !AntigravityIDEProxyWired() {
		t.Fatalf("configure: changed=%v wired=%v err=%v", changed, AntigravityIDEProxyWired(), err)
	}
	configured, err := os.ReadFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if AntigravityIDEProxyWired() {
		t.Fatal("invalid settings reported as wired")
	}
	if err := os.Remove(settings); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(settings, 0o700); err != nil {
		t.Fatal(err)
	}
	if removeAntigravityIDE() || !util.Exists(antigravityIDEStateFile()) {
		t.Fatal("unreadable settings lost recovery state")
	}
	if err := os.Remove(settings); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, configured, 0o600); err != nil {
		t.Fatal(err)
	}
	if !removeAntigravityIDE() {
		t.Fatal("remove failed")
	}
	raw, _ := os.ReadFile(settings)
	if strings.Contains(string(raw), antigravityIDEEndpointKey) || !strings.Contains(string(raw), "editor.fontSize") {
		t.Fatalf("settings not restored: %s", raw)
	}
}

func TestAntigravityIDEProxyPreservesForeignEndpoint(t *testing.T) {
	setTestHome(t)
	settings := antigravityTestSettings(t)
	if err := os.MkdirAll(filepath.Dir(settings), 0o755); err != nil {
		t.Fatal(err)
	}
	foreign := "{\n  \"jetski.cloudCodeUrl\": \"https://user.example\"\n}\n"
	if err := os.WriteFile(settings, []byte(foreign), 0o600); err != nil {
		t.Fatal(err)
	}
	if changed, err := configureAntigravityIDE(); err == nil || changed {
		t.Fatalf("foreign endpoint accepted: changed=%v err=%v", changed, err)
	}
	raw, _ := os.ReadFile(settings)
	if string(raw) != foreign {
		t.Fatal("foreign endpoint changed")
	}
}

func TestAntigravityIDESettingsCandidatesAllOS(t *testing.T) {
	setTestHome(t)
	old := goosForDetect
	t.Cleanup(func() { goosForDetect = old })
	for _, goos := range []string{"linux", "darwin", "windows"} {
		goosForDetect = goos
		paths := antigravityIDESettingsCandidates()
		if len(paths) != 2 || filepath.Base(paths[0]) != "settings.json" || !strings.Contains(paths[0], "Antigravity IDE") {
			t.Fatalf("%s candidates = %v", goos, paths)
		}
	}
}

func TestAntigravityWindowsLegacyPercentUpgrades(t *testing.T) {
	setTestHome(t)
	oldWin, oldGOOS := util.IsWin, goosForDetect
	util.IsWin, goosForDetect = true, "windows"
	t.Cleanup(func() { util.IsWin, goosForDetect = oldWin, oldGOOS })
	t.Setenv("LOCALAPPDATA", filepath.Join(util.Home(), "50%off", "AppData", "Local"))
	dir := filepath.Join(os.Getenv("LOCALAPPDATA"), "agy", "bin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	vendor := filepath.Join(dir, "agy.exe")
	real := filepath.Join(dir, "agy.real.exe")
	bin := antigravityBinFile()
	if err := os.WriteFile(real, []byte("MZfake-agy"), 0o755); err != nil {
		t.Fatal(err)
	}
	legacy := strings.ReplaceAll(renderAntigravityShim(), util.BatchEscape(real), real)
	if err := os.WriteFile(bin, []byte(legacy), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := util.WriteFile(antigravityShimStateFile(), `{"bin":"`+filepath.ToSlash(bin)+`","real":"`+filepath.ToSlash(real)+`","realDigest":"legacy"}`); err != nil {
		t.Fatal(err)
	}
	if changed, err := installAntigravityShim(); err != nil || !changed {
		t.Fatalf("legacy cleanup: changed=%v err=%v", changed, err)
	}
	if !util.Exists(vendor) || util.Exists(bin) || util.Exists(real) || util.Exists(antigravityShimStateFile()) {
		t.Fatal("legacy Windows shim was not restored to agy.exe and cleaned up")
	}
}

func TestAntigravityWindowsShimLifecycle(t *testing.T) {
	setTestHome(t)
	oldWin, oldGOOS := util.IsWin, goosForDetect
	util.IsWin, goosForDetect = true, "windows"
	t.Cleanup(func() { util.IsWin, goosForDetect = oldWin, oldGOOS })
	t.Setenv("LOCALAPPDATA", filepath.Join(util.Home(), "AppData", "Local"))
	dir := filepath.Join(os.Getenv("LOCALAPPDATA"), "agy", "bin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	vendor := filepath.Join(dir, "agy.exe")
	if err := os.WriteFile(vendor, []byte("MZfake-agy"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Windows must not rename agy.exe or install agy.cmd.
	changed, err := installAntigravityShim()
	if err != nil || changed || AntigravityShimWired() {
		t.Fatalf("install on Windows: changed=%v wired=%v err=%v", changed, AntigravityShimWired(), err)
	}
	if !util.Exists(vendor) || util.Exists(filepath.Join(dir, "agy.cmd")) || util.Exists(filepath.Join(dir, "agy.real.exe")) {
		t.Fatal("Windows must leave agy.exe untouched")
	}
	// Legacy agy.cmd + agy.real.exe coexisting with a newer agy.exe must be cleaned up cleanly.
	real := filepath.Join(dir, "agy.real.exe")
	cmdShim := filepath.Join(dir, "agy.cmd")
	if err := os.WriteFile(real, []byte("MZold-agy"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cmdShim, []byte(renderAntigravityShim()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := util.WriteFile(antigravityShimStateFile(), `{"bin":"`+filepath.ToSlash(cmdShim)+`","real":"`+filepath.ToSlash(real)+`","realDigest":"stale"}`); err != nil {
		t.Fatal(err)
	}
	if changed, err := installAntigravityShim(); err != nil || !changed {
		t.Fatalf("legacy coexistence cleanup: changed=%v err=%v", changed, err)
	}
	raw, _ := os.ReadFile(vendor)
	if string(raw) != "MZfake-agy" || util.Exists(cmdShim) || util.Exists(real) || util.Exists(antigravityShimStateFile()) {
		t.Fatal("legacy Windows shim files not cleaned up while preserving newer agy.exe")
	}
}

func TestRemoveFileRetryRetriesTransientLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agy.cmd")
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	orig := osRemove
	t.Cleanup(func() { osRemove = orig })
	calls := 0
	osRemove = func(target string) error {
		calls++
		if calls < 3 {
			return os.ErrPermission
		}
		return orig(target)
	}
	if err := removeFileRetry(path); err != nil {
		t.Fatalf("removeFileRetry: %v", err)
	}
	if calls != 3 {
		t.Fatalf("remove calls = %d, want 3", calls)
	}
	if util.Exists(path) {
		t.Fatal("file must be gone after the retry succeeded")
	}
}

func TestRemoveFileRetryGivesUpOnPersistentLock(t *testing.T) {
	orig := osRemove
	t.Cleanup(func() { osRemove = orig })
	calls := 0
	osRemove = func(string) error {
		calls++
		return os.ErrPermission
	}
	if err := removeFileRetry(filepath.Join(t.TempDir(), "locked")); err == nil {
		t.Fatal("expected an error when the file stays locked")
	}
	if calls != 6 {
		t.Fatalf("remove calls = %d, want 6", calls)
	}
}

func TestAntigravityIDEProxyLifecyclePreservesJSONCComments(t *testing.T) {
	setTestHome(t)
	settings := antigravityTestSettings(t)
	if err := os.MkdirAll(filepath.Dir(settings), 0o755); err != nil {
		t.Fatal(err)
	}
	seed := "// header comment\n{\n  /* block comment */\n  \"editor.fontSize\": 14 // inline comment\n}\n"
	if err := os.WriteFile(settings, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	if !antigravityIDECompatible() {
		t.Fatal("commented settings.json without conflicting key should be compatible")
	}
	changed, err := configureAntigravityIDE()
	if err != nil || !changed || !AntigravityIDEProxyWired() {
		t.Fatalf("configure commented settings: changed=%v wired=%v err=%v", changed, AntigravityIDEProxyWired(), err)
	}
	raw, _ := os.ReadFile(settings)
	for _, want := range []string{"// header comment", "/* block comment */", "// inline comment", antigravityIDEEndpointKey} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("configured settings missing %q:\n%s", want, raw)
		}
	}
	if _, err := util.ParseJsonc(string(raw)); err != nil {
		t.Fatalf("configured settings not valid JSONC: %v\n%s", err, raw)
	}
	if changed2, err2 := configureAntigravityIDE(); err2 != nil || changed2 {
		t.Fatalf("second configure should be no-op: changed=%v err=%v", changed2, err2)
	}
	if !removeAntigravityIDE() {
		t.Fatal("remove failed for commented settings")
	}
	restored, _ := os.ReadFile(settings)
	if strings.Contains(string(restored), antigravityIDEEndpointKey) {
		t.Fatalf("endpoint key not removed:\n%s", restored)
	}
	for _, want := range []string{"// header comment", "/* block comment */", `"editor.fontSize": 14 // inline comment`} {
		if !strings.Contains(string(restored), want) {
			t.Fatalf("restored settings lost %q:\n%s", want, restored)
		}
	}
	if _, err := util.ParseJsonc(string(restored)); err != nil {
		t.Fatalf("restored settings not valid JSONC: %v\n%s", err, restored)
	}
}

func TestAntigravityWriteWindowsUserEnvScriptBroadcastsChange(t *testing.T) {
	script := antigravityWriteWindowsUserEnvScript("http://127.0.0.1:8787")
	want := "[Environment]::SetEnvironmentVariable('" + antigravityWindowsMarker + "', ('proxy=' + $mask), 'User')"
	if !strings.Contains(script, want) {
		t.Fatalf("script missing WM_SETTINGCHANGE broadcast:\n%s", script)
	}
	for i := 0; i < len(script); i++ {
		if script[i] > 127 {
			t.Fatalf("non-ASCII byte at %d: 0x%x", i, script[i])
		}
	}
	if runtime.GOOS == "windows" {
		psFile := filepath.Join(t.TempDir(), "env.ps1")
		if err := os.WriteFile(psFile, []byte(script), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("powershell", "-NoProfile", "-Command", `& {
			$errs = $null
			[System.Management.Automation.Language.Parser]::ParseFile("`+psFile+`", [ref]$null, [ref]$errs)
			if ($errs) { $errs | ForEach-Object { $_.Message }; exit 1 }
		}`)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("PowerShell AST parse failed: %v\n%s", err, out)
		}
	}
}

func TestInstallAntigravityShimAdoptsOrphanedToklessShim(t *testing.T) {
	if !util.IsWin {
		t.Skip("windows-only")
	}
	home := t.TempDir()
	util.SetHomeOverride(home)
	t.Cleanup(func() { util.SetHomeOverride("") })
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))

	binDir := filepath.Join(home, "AppData", "Local", "agy", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "agy.cmd"), []byte(renderAntigravityShim()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "agy.real.exe"), []byte("old-real"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "agy.exe"), []byte("new-vendor"), 0o755); err != nil {
		t.Fatal(err)
	}

	if !antigravityShimCompatible() {
		t.Fatal("antigravityShimCompatible() = false, want true for orphaned Tokless shim")
	}
	changed, err := installAntigravityShim()
	if err != nil || !changed {
		t.Fatalf("installAntigravityShim() = (%v, %v), want (true, nil)", changed, err)
	}
	if _, owned := readAntigravityShimState(); owned {
		t.Fatal("expected antigravity-cli-proxy.json ownership to be removed on Windows")
	}
	if util.Exists(filepath.Join(binDir, "agy.cmd")) || util.Exists(filepath.Join(binDir, "agy.real.exe")) {
		t.Fatal("expected orphaned agy.cmd and agy.real.exe to be removed on Windows")
	}
	gotVendor, err := os.ReadFile(filepath.Join(binDir, "agy.exe"))
	if err != nil || string(gotVendor) != "new-vendor" {
		t.Fatalf("agy.exe = %q (%v), want new-vendor", string(gotVendor), err)
	}
}

func TestRenderAntigravityShimFailOpen(t *testing.T) {
	home := t.TempDir()
	util.SetHomeOverride(home)
	t.Cleanup(func() { util.SetHomeOverride("") })

	rendered := renderAntigravityShim()
	if !looksLikeAntigravityShim(rendered) {
		t.Fatalf("looksLikeAntigravityShim(renderAntigravityShim()) = false")
	}
	for _, want := range []string{
		"--connect-timeout 1 --max-time 1",
		"/health",
		antigravityDirectGeminiURL,
		antigravityDirectCloudCodeURL,
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("rendered shim missing %q:\n%s", want, rendered)
		}
	}
	if util.IsWin {
		for _, want := range []string{"setlocal", `System32\curl.exe`} {
			if !strings.Contains(rendered, want) {
				t.Fatalf("Windows shim missing %q:\n%s", want, rendered)
			}
		}
	}
}
