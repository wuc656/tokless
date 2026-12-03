package util

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// VersionInfo holds installed/latest for one tool. Pointers map to TS null.
type VersionInfo struct {
	Installed *string `json:"installed"`
	Latest    *string `json:"latest"`
	Channel   string  `json:"channel"`
	Present   bool    `json:"present"`
}

type cacheShape struct {
	Ts  int64                  `json:"ts"`
	Map map[string]VersionInfo `json:"map"`
}

func cachePath() string {
	home := Home()
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".cache", "tokless", "versions.json")
}

// VersionCachePath is the versions.json cache path (for tokless info).
func VersionCachePath() string { return cachePath() }

const cacheTTL = 6 * time.Hour

func loadCache() (*cacheShape, bool) {
	p := cachePath()
	if p == "" {
		return nil, false
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, false
	}
	var obj cacheShape
	if json.Unmarshal(b, &obj) != nil {
		return nil, false
	}
	fresh := time.Since(time.UnixMilli(obj.Ts)) <= cacheTTL
	return &obj, fresh
}

func saveCache(m map[string]VersionInfo) {
	p := cachePath()
	if p == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	b, _ := json.MarshalIndent(cacheShape{Ts: time.Now().UnixMilli(), Map: m}, "", "  ")
	_ = os.WriteFile(p, b, 0o644)
}

var defaultHTTPClient = &http.Client{Timeout: 10 * time.Second}

func fetchJSON(u string, out any) bool {
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return false
	}
	req.Header.Set("User-Agent", "tokless")
	req.Header.Set("Accept", "application/json")
	if strings.Contains(u, "api.github.com") {
		if token := os.Getenv("GITHUB_TOKEN"); token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		} else if token := os.Getenv("GH_TOKEN"); token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
	}
	resp, err := defaultHTTPClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	return json.NewDecoder(resp.Body).Decode(out) == nil
}

func fetchRegistryJSON(u string, out any) bool {
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return false
	}
	req.Header.Set("User-Agent", "tokless")
	req.Header.Set("Accept", "application/vnd.npm.install-v1+json; q=1.0, application/json; q=0.8, */*")
	resp, err := defaultHTTPClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	return json.NewDecoder(resp.Body).Decode(out) == nil
}

func strp(s string) *string { return &s }

func pypiLatest(pkg string) *string {
	var data struct {
		Info struct {
			Version string `json:"version"`
		} `json:"info"`
	}
	if !fetchJSON("https://pypi.org/pypi/"+url.QueryEscape(pkg)+"/json", &data) {
		return nil
	}
	return strp(data.Info.Version)
}

func npmLatest(pkg string) *string {
	// Fast path: direct registry query with lightweight corgi header (~50ms vs ~2s npm CLI spawn).
	var data struct {
		DistTags struct {
			Latest string `json:"latest"`
		} `json:"dist-tags"`
	}
	if fetchRegistryJSON(npmRegistryBase()+url.QueryEscape(pkg), &data) && data.DistTags.Latest != "" {
		return strp(data.DistTags.Latest)
	}
	// Fallback: ask npm itself (e.g. private registry, mirror, or auth from .npmrc where direct GET returns 401).
	if v := npmViewLatest(pkg); v != nil {
		return v
	}
	return nil
}

func npmViewLatest(pkg string) *string {
	if m := reSemver.FindStringSubmatch(npmViewField(pkg+"@latest", "version")); m != nil {
		return strp(m[1])
	}
	return nil
}

func npmViewFields(spec string, fields ...string) map[string]string {
	if bun := installerBun(); bun != "" {
		return bunViewFields(bun, spec, fields...)
	}
	npmBin := resolveNpmBinary()
	if npmBin == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, npmBin, append([]string{"info", spec}, append(fields, "--json")...)...)
	PrepareSysProcAttr(c, true)
	c.Env = append(os.Environ(), "NPM_CONFIG_PREFER_OFFLINE=false", "NPM_CONFIG_PREFER_ONLINE=true")
	var out bytes.Buffer
	c.Stdout = &out
	c.Stderr = nil
	if err := c.Run(); err != nil {
		return nil
	}
	res := map[string]string{}
	raw := bytes.TrimSpace(out.Bytes())
	var obj map[string]any
	if json.Unmarshal(raw, &obj) == nil {
		for k, v := range obj {
			if s, ok := v.(string); ok {
				res[k] = s
			}
		}
	} else if len(fields) == 1 {
		res[fields[0]] = strings.Trim(string(raw), "\"")
	}
	return res
}

func npmViewField(spec, field string) string { return npmViewFields(spec, field)[field] }

func githubLatestRelease(repo string) *string {
	var data struct {
		TagName string `json:"tag_name"`
		Name    string `json:"name"`
	}
	if !fetchJSON("https://api.github.com/repos/"+repo+"/releases/latest", &data) {
		return nil
	}
	tag := data.TagName
	if tag == "" {
		tag = data.Name
	}
	if tag == "" {
		return nil
	}
	return strp(strings.TrimPrefix(tag, "v"))
}

var reSemver = regexp.MustCompile(`(\d+\.\d+\.\d+)`)

func rtkInstalledVersion() *string {
	_, v := ResolveRtkBinAndVersion()
	return v
}

var runNpmLs = func(npmBin, pkg string) ExecResult {
	return Run(npmBin, []string{"ls", "-g", "--depth=0", "--json", pkg}, RunOptions{Capture: true})
}

// NpmInstalledVersion reads the installed version of a globally installed npm/bun package.
func NpmInstalledVersion(pkg string) *string {
	prefix := npmPrefix()
	userPrefix := userLocalNpmPrefix()
	if dir := npmPkgDirFromPrefixes(pkg, prefix, userPrefix); dir != "" {
		if v := readPkgVersion(filepath.Join(dir, "package.json")); v != nil {
			return v
		}
	}

	npmBin := ResolveNpmBinary()
	if npmBin != "" {
		r := runNpmLs(npmBin, pkg)
		var j struct {
			Dependencies map[string]struct {
				Version string `json:"version"`
			} `json:"dependencies"`
		}
		if json.Unmarshal([]byte(r.Stdout), &j) == nil {
			if d, ok := j.Dependencies[pkg]; ok && d.Version != "" {
				return strp(d.Version)
			}
		}
		if v := npmPrefixInstalledVersion(prefix, pkg); v != nil {
			return v
		}
		if v := npmPrefixInstalledVersion(userPrefix, pkg); v != nil {
			return v
		}
	}
	return bunInstalledVersion(pkg)
}

func npmInstalledVersion(pkg string) *string { return NpmInstalledVersion(pkg) }

func NpmInstalledVersionExported(pkg string) *string { return NpmInstalledVersion(pkg) }
func RtkInstalledVersion() *string                   { return rtkInstalledVersion() }
func GithubLatestRelease(repo string) *string        { return githubLatestRelease(repo) }
func NpmLatest(pkg string) *string                   { return npmLatest(pkg) }

// bunInstalledVersion resolves a bun-linked bin (e.g. ~/.bun/bin/<pkg>) to its
// package.json and reads the version. Also checks ~/.bun/install/global.
func bunInstalledVersion(pkg string) *string {

	// 1. Resolve symlink: ~/.bun/bin/<pkg> -> ../../node_modules/<pkg>/...
	binLink := filepath.Join(BunHome(), "bin", pkg)
	if real, err := filepath.EvalSymlinks(binLink); err == nil && real != "" {
		dir := filepath.Dir(real)
		if v := readPkgVersion(filepath.Join(dir, "package.json")); v != nil {
			return v
		}
	}
	// 2. Bun global install: ~/.bun/install/global/node_modules/<pkg>/package.json
	if v := readPkgVersion(filepath.Join(BunHome(), "install", "global", "node_modules", pkg, "package.json")); v != nil {
		return v
	}
	return nil
}

func readPkgVersion(pj string) *string {
	b, err := os.ReadFile(pj)
	if err != nil {
		return nil
	}
	var p struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(b, &p) != nil || p.Version == "" {
		return nil
	}
	return strp(p.Version)
}

// GatherVersions returns version info for all tools, cached for 6h.
func GatherVersions() map[string]VersionInfo { return gatherVersions(false) }

func GatherVersionsForce() map[string]VersionInfo { return gatherVersions(true) }

func GatherVersionsForceFor(ids []string) map[string]VersionInfo { return gatherVersions(true, ids...) }

var versionChannels = map[string]string{"rtk": "github", "codegraph": "npm", "context-mode": "npm", "tokless": "npm", "headroom": "uv"}

// gatherVersions probes ids (all tools when empty).
func gatherVersions(force bool, ids ...string) map[string]VersionInfo {
	if os.Getenv("TOKLESS_TEST") == "1" {
		all := map[string]VersionInfo{
			"rtk":          {Installed: strp("0.43.0"), Latest: strp("0.43.0"), Channel: "github", Present: false},
			"codegraph":    {Installed: nil, Latest: strp("1.1.6"), Channel: "npm", Present: false},
			"context-mode": {Installed: nil, Latest: strp("1.0.169"), Channel: "npm", Present: false},
			"headroom":     {Installed: strp("0.35.0"), Latest: strp("0.35.0"), Channel: "uv", Present: HeadroomInstalled()},
			"tokless":      {Installed: strp("0.1.0"), Latest: strp("0.1.0"), Channel: "npm", Present: false},
		}
		if len(ids) == 0 {
			return all
		}
		out := map[string]VersionInfo{}
		for id, v := range all {
			if slices.Contains(ids, id) {
				out[id] = v
			}
		}
		return out
	}
	if len(ids) == 0 {
		ids = toolIDs
	}
	// Latest (network) and installed (local CLI/npm/uv) probes run concurrently.
	var latest map[string]*string
	installedMap := make(map[string]*string, len(ids))
	presentMap := make(map[string]bool, len(ids))
	var wg sync.WaitGroup
	var mu sync.Mutex

	wg.Add(1)
	go func() {
		defer wg.Done()
		latest = cachedLatestFor(force, ids)
	}()

	for _, id := range ids {
		if _, ok := versionChannels[id]; !ok {
			continue
		}
		id := id
		wg.Add(1)
		go func() {
			defer wg.Done()
			inst := InstalledVersionFor(id)
			pres := inst != nil
			if id == "headroom" {
				pres = HeadroomInstalled()
			}
			mu.Lock()
			installedMap[id] = inst
			presentMap[id] = pres
			mu.Unlock()
		}()
	}
	wg.Wait()

	out := map[string]VersionInfo{}
	for _, id := range ids {
		ch, ok := versionChannels[id]
		if !ok {
			continue
		}
		out[id] = VersionInfo{
			Installed: installedMap[id],
			Latest:    latest[id],
			Channel:   ch,
			Present:   presentMap[id],
		}
	}
	return out
}

// LatestVersionFor returns one tool's latest available version (cached).
func LatestVersionFor(id string) *string {
	return cachedLatest(false)[id]
}

// InstalledVersionFor reads one tool's live installed version (nil if absent).
func InstalledVersionFor(id string) *string {
	switch id {
	case "rtk":
		return rtkInstalledVersion()
	case "codegraph":
		return npmInstalledVersion("@colbymchenry/codegraph")
	case "context-mode":
		return npmInstalledVersion("context-mode")
	case "headroom":
		return HeadroomInstalledVersion()
	case "tokless":
		return npmInstalledVersion("tokless")
	}
	return nil
}

// InstalledPathFor returns a tool's on-disk path, or "" if missing.
func InstalledPathFor(id string) string {
	switch id {
	case "rtk":
		return ResolveRtkBin()
	case "codegraph":
		return npmPkgDir("@colbymchenry/codegraph")
	case "context-mode":
		return npmPkgDir("context-mode")
	case "tokless":
		return npmPkgDir("tokless")
	case "headroom":
		if !HeadroomInstalled() {
			return ""
		}
		return HeadroomBin()
	}
	return ""
}

// uvToolPath returns the uv-installed tool's bin path for id, or "".
func uvToolPath(id, exe string) string {
	if exe == "" {
		return ""
	}
	for _, tools := range HeadroomUVToolDirs() {
		bin := filepath.Join(tools, id, "bin", exe)
		if Exists(bin) {
			return bin
		}
	}
	return ""
}

// npmPkgDir finds a global npm/bun package directory.
func npmPkgDir(pkg string) string {
	return npmPkgDirFromPrefixes(pkg, npmPrefix(), userLocalNpmPrefix())
}

func npmPkgDirFromPrefixes(pkg, npmPrefix, userPrefix string) string {
	var dirs []string
	for _, prefix := range []string{npmPrefix, userPrefix} {
		if prefix == "" {
			continue
		}
		if IsWin {
			dirs = append(dirs, filepath.Join(prefix, "node_modules", pkg))
		} else {
			dirs = append(dirs, filepath.Join(prefix, "lib", "node_modules", pkg))
		}
	}
	dirs = append(dirs, filepath.Join(BunHome(), "install", "global", "node_modules", pkg))
	if npmBin := resolveNpmBinary(); npmBin != "" && filepath.Base(filepath.Dir(npmBin)) == "bin" {
		prefix := filepath.Dir(filepath.Dir(npmBin))
		if IsWin {
			dirs = append(dirs, filepath.Join(prefix, "node_modules", pkg))
		} else {
			dirs = append(dirs, filepath.Join(prefix, "lib", "node_modules", pkg))
		}
	}
	for _, d := range dirs {
		if Exists(filepath.Join(d, "package.json")) {
			return d
		}
	}
	return ""
}

var toolIDs = []string{"rtk", "codegraph", "context-mode", "tokless", "headroom"}

var latestFetcher = fetchLatestFor

// fetchLatestFor resolves one tool's latest upstream version (nil on failure).
func fetchLatestFor(id string) *string {
	switch id {
	case "rtk":
		return githubLatestRelease("rtk-ai/rtk")
	case "codegraph":
		return npmLatest("@colbymchenry/codegraph")
	case "context-mode": // capped at the supported major
		if v, err := ContextModeLatestVersion(); err == nil {
			return &v
		}
		return nil
	case "tokless":
		return npmLatest("tokless")
	case "headroom":
		return pypiLatest("headroom-ai")
	}
	return nil
}

// cachedLatest returns the latest-version lookups, cached to disk (6h TTL).
func cachedLatest(force bool) map[string]*string { return cachedLatestFor(force, toolIDs) }

func cachedLatestFor(force bool, ids []string) map[string]*string {
	if os.Getenv("TOKLESS_TEST") == "1" {
		m := map[string]*string{}
		for k, v := range GatherVersions() {
			m[k] = v.Latest
		}
		return m
	}

	cache, fresh := loadCache()
	result := map[string]*string{}
	if cache != nil {
		for k, v := range cache.Map {
			if v.Latest != nil {
				result[k] = v.Latest
			}
		}
	}

	// Fetch needed ids in parallel; npm CLI spawn is heavy, so pay it once in
	// wall-clock time rather than once per tool.
	var todo []string
	for _, id := range ids {
		if result[id] != nil && fresh && !force {
			continue
		}
		todo = append(todo, id)
	}
	fetched := false
	if len(todo) > 0 {
		var wg sync.WaitGroup
		var mu sync.Mutex
		got := make(map[string]*string, len(todo))
		for _, id := range todo {
			wg.Add(1)
			go func(id string) {
				defer wg.Done()
				if v := latestFetcher(id); v != nil {
					mu.Lock()
					got[id] = v
					mu.Unlock()
				}
			}(id)
		}
		wg.Wait()
		for id, v := range got {
			result[id] = v
			fetched = true
		}
	}

	// Persist on any successful fetch, or when forced.
	if fetched || force {
		store := map[string]VersionInfo{}
		for k, v := range result {
			if v != nil {
				store[k] = VersionInfo{Latest: v}
			}
		}
		saveCache(store)
	}
	return result
}

type semver struct {
	core []int
	pre  []string
}

func parseSemver(s string) semver {
	s = strings.TrimPrefix(s, "v")
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s = s[:i]
	}
	coreStr, preStr, hasPre := strings.Cut(s, "-")
	coreParts := strings.Split(coreStr, ".")
	core := make([]int, len(coreParts))
	for i, p := range coreParts {
		n, _ := strconv.Atoi(p)
		core[i] = n
	}
	var pre []string
	if hasPre && preStr != "" {
		pre = strings.Split(preStr, ".")
	}
	return semver{core: core, pre: pre}
}

func comparePrerelease(a, b []string) int {
	switch {
	case len(a) == 0 && len(b) == 0:
		return 0
	case len(a) == 0:
		return 1
	case len(b) == 0:
		return -1
	}
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		if a[i] == b[i] {
			continue
		}
		na, errA := strconv.Atoi(a[i])
		nb, errB := strconv.Atoi(b[i])
		switch {
		case errA == nil && errB == nil:
			if na > nb {
				return 1
			}
			return -1
		case errA == nil:
			return -1 // numeric identifiers always have lower precedence than non-numeric
		case errB == nil:
			return 1
		case a[i] > b[i]:
			return 1
		default:
			return -1
		}
	}
	if len(a) > len(b) {
		return 1
	}
	if len(a) < len(b) {
		return -1
	}
	return 0
}

// SemverCompare returns -1/0/1 comparing two SemVer 2.0.0 version strings.
func SemverCompare(a, b *string) int {
	if a == nil && b == nil {
		return 0
	}
	if a == nil {
		return -1
	}
	if b == nil {
		return 1
	}
	va, vb := parseSemver(*a), parseSemver(*b)
	n := len(va.core)
	if len(vb.core) > n {
		n = len(vb.core)
	}
	for i := 0; i < n; i++ {
		da, db := 0, 0
		if i < len(va.core) {
			da = va.core[i]
		}
		if i < len(vb.core) {
			db = vb.core[i]
		}
		if da != db {
			if da > db {
				return 1
			}
			return -1
		}
	}
	return comparePrerelease(va.pre, vb.pre)
}

func SemverGte(a, b string) bool { return SemverCompare(&a, &b) >= 0 }

func CountOutdated(m map[string]VersionInfo) int {
	n := 0
	for _, v := range m {
		if v.Installed != nil && v.Latest != nil && SemverCompare(v.Installed, v.Latest) < 0 {
			n++
		}
	}
	return n
}

func BustVersionCache() {
	_ = os.Remove(cachePath())
}
