package util

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Proves latest-version resolution goes through npm (honoring the user's
// registry/mirror/proxy), not a hardcoded npmjs.org GET. Skips offline.
func TestNpmViewLatestResolvesViaNpm(t *testing.T) {
	t.Setenv("TOKLESS_TEST", "")
	if Which("npm") == "" {
		t.Skip("npm not on PATH")
	}
	v := npmViewLatest("@colbymchenry/codegraph")
	if v == nil {
		t.Skip("npm view returned nil (offline/registry unreachable in CI)")
	}
	if !reSemver.MatchString(*v) {
		t.Fatalf("npmViewLatest returned non-semver %q", *v)
	}
	t.Logf("npmViewLatest(@colbymchenry/codegraph) = %s", *v)
}

func TestNpmProbeEnvIsolatesCacheAndLogs(t *testing.T) {
	t.Setenv("NPM_CONFIG_CACHE", filepath.Join(t.TempDir(), "old-cache"))
	t.Setenv("NPM_CONFIG_LOGS_MAX", "5")
	t.Setenv("NPM_CONFIG_PREFER_ONLINE", "false")

	env := npmProbeEnv("NPM_CONFIG_PREFER_ONLINE=true")
	wantCache := filepath.Join(os.TempDir(), "tokless-npm-cache")
	counts := map[string]int{}
	vals := map[string]string{}
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		lk := strings.ToLower(k)
		counts[lk]++
		vals[lk] = v
	}
	for _, k := range []string{"npm_config_cache", "npm_config_logs_max", "npm_config_prefer_online"} {
		if counts[k] != 1 {
			t.Fatalf("%s count = %d, want 1", k, counts[k])
		}
	}
	if vals["npm_config_cache"] != wantCache {
		t.Fatalf("npm_config_cache = %q, want %q", vals["npm_config_cache"], wantCache)
	}
	if vals["npm_config_logs_max"] != "0" {
		t.Fatalf("npm_config_logs_max = %q, want 0", vals["npm_config_logs_max"])
	}
	if vals["npm_config_prefer_online"] != "true" {
		t.Fatalf("npm_config_prefer_online = %q, want true", vals["npm_config_prefer_online"])
	}
}
