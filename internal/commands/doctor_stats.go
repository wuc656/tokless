package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/HoangP8/tokless/internal/util"
)

type savingsData struct {
	Lifetime struct {
		TokensSaved        int64   `json:"tokens_saved"`
		TokensBefore       int64   `json:"tokens_before"`
		CostUSD            float64 `json:"cost_usd"`
		Calls              int64   `json:"calls"`
		Percent            float64 `json:"savings_percent"`
		NewInputTokens     int64   `json:"new_input_tokens"`
		NewInputSavingsPct float64 `json:"new_input_savings_percent"`
	} `json:"lifetime"`
	Windows map[string]struct {
		TokensSaved int64   `json:"tokens_saved"`
		CostUSD     float64 `json:"cost_usd"`
		Calls       int64   `json:"calls"`
		Percent     float64 `json:"savings_percent"`
	} `json:"windows"`
	Models []struct {
		Model              string  `json:"model"`
		TokensSaved        int64   `json:"tokens_saved"`
		TokensBefore       int64   `json:"tokens_before"`
		CostUSD            float64 `json:"cost_usd"`
		Calls              int64   `json:"calls"`
		Percent            float64 `json:"savings_percent"`
		NewInputTokens     int64   `json:"new_input_tokens"`
		NewInputSavingsPct float64 `json:"new_input_savings_percent"`
	} `json:"by_model"`
	Clients []struct {
		Client       string  `json:"client"`
		TokensSaved  int64   `json:"tokens_saved"`
		TokensBefore int64   `json:"tokens_before"`
		CostUSD      float64 `json:"cost_usd"`
		Calls        int64   `json:"calls"`
		Percent      float64 `json:"savings_percent"`
	} `json:"by_client"`
}

type perfData struct {
	Models []struct {
		Model        string  `json:"model"`
		Requests     int64   `json:"requests"`
		TokensBefore int64   `json:"tokens_before"`
		TokensSaved  int64   `json:"tokens_saved"`
		SavingsPct   float64 `json:"savings_pct"`
	} `json:"by_model"`
	CacheRead        int64   `json:"cache_read_tokens"`
	CacheWrite       int64   `json:"cache_write_tokens"`
	CacheHit         float64 `json:"cache_hit_pct"`
	Requests         int64   `json:"total_requests"`
	TokensSaved      int64   `json:"total_tokens_saved"`
	ToolSaved        int64   `json:"tool_saved"`
	TotalRequests    int64   `json:"requests"`
	TotalTokensSaved int64   `json:"tokens_saved"`
	Transforms       []struct {
		Transform string `json:"transform"`
		Uses      int64  `json:"uses"`
	} `json:"by_transform"`
}

func parsePerf(raw string) (perfData, error) {
	start := strings.IndexByte(raw, '{')
	if start < 0 {
		return perfData{}, fmt.Errorf("JSON object not found")
	}
	var data perfData
	err := json.Unmarshal([]byte(raw[start:]), &data)
	return data, err
}

func contextModeV2ProjectsDir(home string) string {
	return filepath.Join(home, ".context-mode", "projects")
}

func contextModeStoreStats(home string) string {
	root := filepath.Join(home, ".config", "opencode", "context-mode")
	if util.IsWin {
		if v := os.Getenv("APPDATA"); v != "" {
			root = filepath.Join(v, "context-mode")
		}
	} else if v := os.Getenv("XDG_DATA_HOME"); v != "" {
		root = filepath.Join(v, "context-mode")
	}
	count := 0
	var size int64
	for _, dir := range []string{filepath.Join(root, "sessions"), filepath.Join(root, "content"), contextModeV2ProjectsDir(home)} {
		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				return nil
			}
			if strings.HasSuffix(strings.ToLower(d.Name()), ".db") {
				info, e := d.Info()
				if e == nil {
					count++
					size += info.Size()
				}
			}
			return nil
		})
	}
	store := "no indexed data"
	if count > 0 {
		store = fmt.Sprintf("store %d DBs, %.1f MB", count, float64(size)/(1024*1024))
	}
	return store
}

func contextModeSidecarStats(sessionsDir string) string {
	files, err := filepath.Glob(filepath.Join(sessionsDir, "stats-*.json"))
	if err != nil {
		return ""
	}
	var newest, newestFallback string
	var newestTime, fallbackTime int64
	for _, file := range files {
		info, err := os.Stat(file)
		if err != nil {
			continue
		}
		raw, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		var candidate struct {
			UpdatedAt int64 `json:"updated_at"`
		}
		if json.Unmarshal(raw, &candidate) != nil {
			continue
		}
		updated := candidate.UpdatedAt
		if updated == 0 {
			updated = info.ModTime().UnixMilli()
		}
		if newestFallback == "" || updated > fallbackTime {
			newestFallback, fallbackTime = file, updated
		}
		pid, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(filepath.Base(file), "stats-pid-"), ".json"))
		if err != nil {
			continue
		}
		cmdline, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
		cmd := string(cmdline)
		if err != nil || !strings.Contains(cmd, "context-mode") || (!strings.Contains(cmd, "node") && !strings.Contains(cmd, "/context-mode")) || strings.Contains(cmd, "tokless run-mcp") {
			continue
		}
		parentRaw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if err != nil {
			continue
		}
		fields := strings.Fields(string(parentRaw))
		if len(fields) < 4 {
			continue
		}
		parentPID, err := strconv.Atoi(fields[3])
		if err != nil {
			continue
		}
		parentCmd, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", parentPID))
		parent := strings.ToLower(string(parentCmd))
		if err != nil || !strings.Contains(parent, "opencode") || strings.Contains(parent, "--mcp-config") {
			continue
		}
		if newest == "" || updated > newestTime {
			newest, newestTime = file, updated
		}
	}
	if newest == "" {
		newest = newestFallback
	}
	if newest == "" {
		return ""
	}
	raw, err := os.ReadFile(newest)
	if err != nil {
		return ""
	}
	var data struct {
		TotalCalls           *int64   `json:"total_calls"`
		TokensSaved          *int64   `json:"tokens_saved"`
		Reduction            *float64 `json:"reduction_percent"`
		TokensSavedSession   *int64   `json:"tokens_saved_session"`
		DollarsSavedSession  *float64 `json:"dollars_saved_session"`
		TokensSavedLifetime  *int64   `json:"tokens_saved_lifetime"`
		DollarsSavedLifetime *float64 `json:"dollars_saved_lifetime"`
		DollarsSaved         *float64 `json:"dollars_saved"`
		ReductionPct         *float64 `json:"reduction_pct"`
		CacheHits            *int64   `json:"cache_hits"`
		CacheBytesSaved      *int64   `json:"cache_bytes_saved"`
		KeptOut              *int64   `json:"kept_out"`
		BytesIndexed         *int64   `json:"bytes_indexed"`
		BytesReturned        *int64   `json:"bytes_returned"`
		BytesSandboxed       *int64   `json:"bytes_sandboxed"`
		TotalProcessed       *int64   `json:"total_processed"`
		ByTool               map[string]struct {
			Calls int64 `json:"calls"`
			Bytes int64 `json:"bytes"`
		} `json:"by_tool"`
	}
	if json.Unmarshal(raw, &data) != nil {
		return ""
	}
	var parts []string
	if data.TotalCalls == nil {
		return "stats unavailable"
	}
	// total_calls and the session counters belong to one MCP server process
	// (the sidecar file is stats-pid-<pid>.json); the lifetime counters are global.
	pid := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(newest), "stats-pid-"), ".json")
	session := []string{humanCount(*data.TotalCalls) + " calls"}
	if data.TokensSaved != nil {
		session = append(session, humanCount(*data.TokensSaved)+" tokens")
	}
	if data.DollarsSavedSession != nil {
		session = append(session, humanUSD(*data.DollarsSavedSession))
	}
	if data.ReductionPct != nil {
		session = append(session, fmt.Sprintf("%.1f%% reduction", *data.ReductionPct))
	} else if data.Reduction != nil {
		session = append(session, fmt.Sprintf("%.1f%% reduction", *data.Reduction))
	}
	parts = append(parts, "session (pid "+pid+"): "+strings.Join(session, ", "))
	if data.TokensSavedLifetime == nil && data.TokensSaved != nil {
		data.TokensSavedLifetime = data.TokensSaved
	}
	var lifetime []string
	if data.TokensSavedLifetime != nil {
		lifetime = append(lifetime, humanCount(*data.TokensSavedLifetime)+" tokens")
	}
	if data.DollarsSavedLifetime != nil {
		lifetime = append(lifetime, humanUSD(*data.DollarsSavedLifetime))
	} else if data.DollarsSaved != nil {
		lifetime = append(lifetime, humanUSD(*data.DollarsSaved))
	}
	if len(lifetime) > 0 {
		parts = append(parts, "lifetime: "+strings.Join(lifetime, " / "))
	}
	if data.CacheHits != nil || data.CacheBytesSaved != nil {
		parts = append(parts, fmt.Sprintf("cache %s hits / %s saved", ptrCount(data.CacheHits), ptrCount(data.CacheBytesSaved)))
	}
	if data.KeptOut != nil {
		parts = append(parts, "kept out "+humanCount(*data.KeptOut))
	}
	if data.BytesIndexed != nil || data.BytesReturned != nil || data.BytesSandboxed != nil || data.TotalProcessed != nil {
		parts = append(parts, fmt.Sprintf("bytes indexed/returned/sandboxed/processed %s/%s/%s/%s", ptrCount(data.BytesIndexed), ptrCount(data.BytesReturned), ptrCount(data.BytesSandboxed), ptrCount(data.TotalProcessed)))
	}
	tools := make([]string, 0, len(data.ByTool))
	for name := range data.ByTool {
		tools = append(tools, name)
	}
	sort.Slice(tools, func(i, j int) bool { return data.ByTool[tools[i]].Calls > data.ByTool[tools[j]].Calls })
	for i, name := range tools {
		if i == 3 {
			break
		}
		item := data.ByTool[name]
		parts = append(parts, fmt.Sprintf("tool %s %s calls/%s bytes", name, humanCount(item.Calls), humanCount(item.Bytes)))
	}
	return strings.Join(parts, " | ")
}

func ptrCount(n *int64) string {
	if n == nil {
		return "—"
	}
	return humanCount(*n)
}

func parseSavings(raw string) (savingsData, error) {
	var stats savingsData
	err := json.Unmarshal([]byte(raw), &stats)
	return stats, err
}

func humanCount(n int64) string {
	if n >= 1_000_000 {
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	}
	if n >= 1_000 {
		return fmt.Sprintf("%.1fK", float64(n)/1_000)
	}
	return strconv.FormatInt(n, 10)
}

func humanUSD(n float64) string { return fmt.Sprintf("$%.2f", n) }

func runDoctorCommand(binary string, args ...string) (string, error) {
	return runDoctorCommandTimeout(4*time.Second, binary, args...)
}

func runDoctorCommandTimeout(d time.Duration, binary string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	sc := exec.CommandContext(ctx, binary, args...)
	util.PrepareSysProcAttr(sc, true)
	out, err := sc.Output()
	return strings.TrimSpace(string(out)), err
}

// toolStatsBinary returns the executable to invoke for local stats.
// Node tools expose a package directory via InstalledPathFor, so resolve the
// real binary instead.
func toolStatsBinary(tool string) string {
	if tool == "codegraph" {
		return util.ResolveCodegraphBin()
	}
	return util.InstalledPathFor(tool)
}

func doctorToolStats(projectDir string, isProject bool) map[string][]string {
	stats := make(map[string][]string)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, tool := range []string{"headroom", "rtk", "codegraph", "context-mode"} {
		tool := tool
		if tool == "codegraph" && !isProject {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			var rows []string
			switch tool {
			case "context-mode":
				if toolStatsBinary(tool) != "" {
					rows = contextModeStats(util.Home())
				}
			case "headroom":
				if toolStatsBinary(tool) != "" {
					rows = headroomStatsSummary()
				}
			default:
				bin := toolStatsBinary(tool)
				if bin == "" {
					return
				}
				args := []string{"gain"}
				if tool == "codegraph" {
					args = []string{"status", "--json", projectDir}
				}
				var out string
				var err error
				if tool == "codegraph" {
					ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
					cmdBin, cmdArgs := bin, args
					if util.IsWin && (strings.HasSuffix(strings.ToLower(bin), ".cmd") || strings.HasSuffix(strings.ToLower(bin), ".bat")) {
						cmdBin = "cmd"
						cmdArgs = append([]string{"/c", bin}, args...)
					}
					res := util.Run(cmdBin, cmdArgs, util.RunOptions{Capture: true, Ctx: ctx})
					cancel()
					out = strings.TrimSpace(res.Stdout)
					if res.Code != 0 {
						err = fmt.Errorf("exit %d", res.Code)
					}
				} else {
					out, err = runDoctorCommand(bin, args...)
				}
				if err != nil {
					rows = []string{statusInfo("unavailable")}
				} else {
					rows = labelledStats(tool, out)
				}
			}
			if rows != nil {
				mu.Lock()
				stats[tool] = rows
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return stats
}

func contextModeStats(home string) []string {
	root := filepath.Join(home, ".config", "opencode", "context-mode")
	if util.IsWin {
		if v := os.Getenv("APPDATA"); v != "" {
			root = filepath.Join(v, "context-mode")
		}
	} else if v := os.Getenv("XDG_DATA_HOME"); v != "" {
		root = filepath.Join(v, "context-mode")
	}
	rows := []string{contextModeStoreStats(home)}
	if v2Rows := contextModeV2SQLiteStats(home); len(v2Rows) > 0 {
		rows = append(rows, v2Rows...)
	} else if side := contextModeSidecarStats(filepath.Join(root, "sessions")); side != "" {
		rows = append(rows, strings.Split(side, " | ")...)
	}
	return rows
}

const contextModeV2StatsScript = `const {DatabaseSync}=require("node:sqlite"),fs=require("node:fs"),path=require("node:path"),root=process.argv[1];` +
	`let calls=0,produced=0,returned=0,sources=0,chunks=0,bytes=0;` +
	`for(const d of fs.readdirSync(root)){` +
	`const p=path.join(root,d,"context.db");if(!fs.existsSync(p))continue;let db;` +
	`try{db=new DatabaseSync(p,{readOnly:true});` +
	`const ev=db.prepare("SELECT COUNT(*) AS calls, COALESCE(SUM(sandbox_bytes),0) AS produced, COALESCE(SUM(returned_bytes),0) AS returned FROM events WHERE tool IS NOT NULL AND kind <> 'cost' AND tool <> 'ctx_stats'").get();` +
	`const sr=db.prepare("SELECT COUNT(*) AS sources, COALESCE(SUM(chunk_count),0) AS chunks, COALESCE(SUM(bytes_total),0) AS bytes FROM sources").get();` +
	`calls+=Number(ev.calls||0);produced+=Number(ev.produced||0);returned+=Number(ev.returned||0);` +
	`sources+=Number(sr.sources||0);chunks+=Number(sr.chunks||0);bytes+=Number(sr.bytes||0);` +
	`}catch{}finally{try{if(db)db.close();}catch{}}` +
	`}` +
	`console.log(JSON.stringify({calls,produced,returned,sources,chunks,bytes}));`

func contextModeV2SQLiteStats(home string) []string {
	projectsDir := contextModeV2ProjectsDir(home)
	if !util.Exists(projectsDir) {
		return nil
	}
	nodeBin := ""
	if rt, err := util.ResolveContextMode(); err == nil && rt.Node != "" {
		nodeBin = rt.Node
	}
	if nodeBin == "" {
		nodeBin = util.ResolveNodeBinary()
	}
	if nodeBin == "" {
		return nil
	}
	out, err := runDoctorCommandTimeout(3*time.Second, nodeBin, "-e", contextModeV2StatsScript, projectsDir)
	if err != nil || out == "" {
		return nil
	}
	return formatContextModeV2Stats(out)
}

func formatContextModeV2Stats(raw string) []string {
	var data struct {
		Calls    int64 `json:"calls"`
		Produced int64 `json:"produced"`
		Returned int64 `json:"returned"`
		Sources  int64 `json:"sources"`
		Chunks   int64 `json:"chunks"`
		Bytes    int64 `json:"bytes"`
	}
	if json.Unmarshal([]byte(raw), &data) != nil {
		return nil
	}
	var rows []string
	if data.Calls > 0 {
		savedBytes := data.Produced - data.Returned
		if savedBytes < 0 {
			savedBytes = 0
		}
		tokensSaved := savedBytes / 4
		pct := 0.0
		if data.Produced > 0 {
			pct = float64(savedBytes) * 100 / float64(data.Produced)
		}
		rows = append(rows, fmt.Sprintf("lifetime: %s calls, ~%s tokens saved (%.1f%% reduction)", humanCount(data.Calls), humanCount(tokensSaved), pct))
	}
	if data.Sources > 0 {
		rows = append(rows, fmt.Sprintf("indexed: %s sources, %s chunks (%s bytes)", humanCount(data.Sources), humanCount(data.Chunks), humanCount(data.Bytes)))
	}
	return rows
}

func headroomStatsRows(savingsRaw, perfRaw string) []string {
	var rows []string
	if data, err := parseSavings(savingsRaw); err == nil {
		lifetimeRow := fmt.Sprintf("lifetime: %s saved, %s, %s calls, %.1f%%", humanCount(data.Lifetime.TokensSaved), humanUSD(data.Lifetime.CostUSD), humanCount(data.Lifetime.Calls), data.Lifetime.Percent)
		if data.Lifetime.NewInputSavingsPct > 0 && data.Lifetime.NewInputSavingsPct != data.Lifetime.Percent {
			lifetimeRow += fmt.Sprintf(" (new-input %.1f%%)", data.Lifetime.NewInputSavingsPct)
		}
		rows = append(rows, lifetimeRow)
		for _, window := range []struct{ key, label string }{{"today", "today"}, {"last_7_days", "7d"}, {"last_30_days", "30d"}} {
			if w, ok := data.Windows[window.key]; ok {
				rows = append(rows, fmt.Sprintf("%s: %s saved, %s, %s calls", window.label, humanCount(w.TokensSaved), humanUSD(w.CostUSD), humanCount(w.Calls)))
			}
		}
	}
	if perfRaw != "" {
		if perf, err := parsePerf(perfRaw); err == nil {
			requests, saved := perf.Requests, perf.TokensSaved
			if requests == 0 {
				requests = perf.TotalRequests
			}
			if saved == 0 {
				saved = perf.TotalTokensSaved
			}
			reqLabel := humanCount(requests)
			var ptReqs int64
			for _, m := range perf.Models {
				if strings.HasPrefix(strings.ToLower(m.Model), "passthrough:") {
					ptReqs += m.Requests
				}
			}
			if ptReqs > 0 {
				reqLabel += fmt.Sprintf(" (excl. %s passthrough)", humanCount(ptReqs))
			}
			rows = append(rows, fmt.Sprintf("perf: %s requests, cache hit %.1f%%, %s tokens saved (%s tool saved)", reqLabel, perf.CacheHit, humanCount(saved), humanCount(perf.ToolSaved)))
			if len(perf.Transforms) > 0 {
				rows = append(rows, fmt.Sprintf("transform %s: %s uses", perf.Transforms[0].Transform, humanCount(perf.Transforms[0].Uses)))
			}
		}
	}
	if len(rows) == 0 {
		return []string{util.C.Dim("unavailable")}
	}
	rows = append(rows, "per-port stats unavailable: headroom has no port dimension")
	return rows
}

func headroomTopModelsSummary(data savingsData) string {
	type item struct {
		model      string
		saved      int64
		pct        float64
		newInputPc float64
	}
	var items []item
	for _, m := range data.Models {
		if m.TokensSaved <= 0 || m.Model == "" || strings.HasPrefix(strings.ToLower(m.Model), "passthrough:") {
			continue
		}
		items = append(items, item{
			model:      m.Model,
			saved:      m.TokensSaved,
			pct:        m.Percent,
			newInputPc: m.NewInputSavingsPct,
		})
	}
	if len(items) == 0 {
		return ""
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].saved != items[j].saved {
			return items[i].saved > items[j].saved
		}
		return items[i].model < items[j].model
	})
	if len(items) > 3 {
		items = items[:3]
	}
	parts := make([]string, 0, len(items))
	for _, it := range items {
		if it.newInputPc > it.pct {
			parts = append(parts, fmt.Sprintf("%s %s (%.1f%% / new-input %.1f%%)", it.model, humanCount(it.saved), it.pct, it.newInputPc))
		} else {
			parts = append(parts, fmt.Sprintf("%s %s (%.1f%%)", it.model, humanCount(it.saved), it.pct))
		}
	}
	return strings.Join(parts, ", ")
}

func headroomStatsSummary() []string {
	bin := util.InstalledPathFor("headroom")
	if bin == "" {
		return []string{util.C.Dim("unavailable")}
	}
	var raw, perfRaw string
	var err, perfErr error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		raw, err = runDoctorCommandTimeout(20*time.Second, bin, "savings", "--json")
	}()
	go func() {
		defer wg.Done()
		perfRaw, perfErr = runDoctorCommandTimeout(20*time.Second, bin, "perf", "--format", "json", "--hours", "720")
	}()
	wg.Wait()
	if err != nil {
		raw = ""
	}
	if perfErr != nil {
		perfRaw = ""
	}
	rows := headroomStatsRows(raw, perfRaw)
	if !util.IsRunningInTest() {
		if extra := fetchHeadroomHealthRow(util.HeadroomProxyURL() + "/stats"); extra != "" {
			rows = append(rows, extra)
		}
	}
	return rows
}

func fetchHeadroomHealthRow(url string) string {
	client := &http.Client{Timeout: 1500 * time.Millisecond}
	resp, err := client.Get(url)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil || len(body) == 0 {
		return ""
	}
	return headroomRecentHealthRow(string(body))
}

func headroomRecentHealthRow(statsJSON string) string {
	var payload struct {
		CCRRetrievals  int64 `json:"ccr_retrievals"`
		RecentRequests []struct {
			Provider        string  `json:"provider"`
			Model           string  `json:"model"`
			OriginalTokens  int64   `json:"original_tokens"`
			CacheReadTokens int64   `json:"cache_read_tokens"`
			Timestamp       float64 `json:"timestamp"`
		} `json:"recent_requests"`
	}
	if json.Unmarshal([]byte(statsJSON), &payload) != nil {
		return ""
	}
	type prevState struct {
		cacheRead int64
		ts        float64
	}
	prevByKey := map[string]prevState{}
	var anomalies int
	for _, r := range payload.RecentRequests {
		if r.Model == "" || strings.HasPrefix(strings.ToLower(r.Model), "passthrough:") {
			continue
		}
		key := r.Provider + "|" + r.Model
		if prev, ok := prevByKey[key]; ok {
			withinWindow := r.Timestamp == 0 || prev.ts == 0 || (r.Timestamp-prev.ts >= 0 && r.Timestamp-prev.ts < 180)
			if withinWindow && r.OriginalTokens >= 20000 && prev.cacheRead > 0 && (r.CacheReadTokens == 0 || r.CacheReadTokens < prev.cacheRead/2) {
				anomalies++
			}
		}
		prevByKey[key] = prevState{cacheRead: r.CacheReadTokens, ts: r.Timestamp}
	}
	var parts []string
	if anomalies > 0 {
		parts = append(parts, fmt.Sprintf("cache-drop warnings: %d", anomalies))
	}
	if payload.CCRRetrievals > 0 {
		parts = append(parts, fmt.Sprintf("headroom_retrieve: %s calls", humanCount(payload.CCRRetrievals)))
	}
	return strings.Join(parts, ", ")
}

func labelledStats(tool, out string) []string {
	if tool == "codegraph" {
		return codegraphStats(out)
	}
	if tool == "context-mode" {
		return []string{out}
	}
	if tool == "rtk" {
		return rtkStats(out)
	}
	var rows []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		switch {
		case strings.HasPrefix(line, "Total commands:") && tool == "rtk",
			strings.HasPrefix(line, "Tokens saved:") && tool == "rtk",
			strings.HasPrefix(line, "Efficiency meter:") && tool == "rtk",
			strings.HasPrefix(line, "Files:") && tool == "codegraph",
			strings.HasPrefix(line, "Nodes:") && tool == "codegraph",
			strings.HasPrefix(line, "Edges:") && tool == "codegraph",
			strings.HasPrefix(line, "DB Size:") && tool == "codegraph":
			rows = append(rows, line)
		}
	}
	if len(rows) == 0 {
		return []string{statusInfo("unavailable — no recognized stats output")}
	}
	return rows
}

func codegraphStats(raw string) []string {
	var d struct {
		Files   int    `json:"fileCount"`
		Nodes   int    `json:"nodeCount"`
		Edges   int    `json:"edgeCount"`
		DB      int64  `json:"dbSizeBytes"`
		WAL     int64  `json:"walSizeBytes"`
		Last    string `json:"lastIndexed"`
		Pending struct {
			Added    int `json:"added"`
			Modified int `json:"modified"`
			Removed  int `json:"removed"`
		} `json:"pendingChanges"`
		Kinds     map[string]int `json:"nodesByKind"`
		Languages []string       `json:"languages"`
	}
	if json.Unmarshal([]byte(raw), &d) != nil || d.Files == 0 {
		return []string{statusInfo("unavailable — no recognized stats output")}
	}
	rows := []string{fmt.Sprintf("Files %d / Nodes %s / Edges %s", d.Files, humanCount(int64(d.Nodes)), humanCount(int64(d.Edges))), fmt.Sprintf("DB %.2f MB / WAL %.2f MB", float64(d.DB)/1048576, float64(d.WAL)/1048576), "Indexed: " + d.Last, fmt.Sprintf("Pending: +%d ~%d -%d", d.Pending.Added, d.Pending.Modified, d.Pending.Removed)}
	rows = append(rows, "Kinds: "+topMap(d.Kinds, 3), "Languages: "+strings.Join(capped(d.Languages, 3), ", "))
	return rows
}

func capped(items []string, n int) []string {
	if len(items) > n {
		return items[:n]
	}
	return items
}

func topMap[T ~int | ~int64](m map[string]T, cap int) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return m[keys[i]] > m[keys[j]] })
	if len(keys) > cap {
		keys = keys[:cap]
	}
	vals := make([]string, 0, len(keys))
	for _, k := range keys {
		vals = append(vals, fmt.Sprintf("%s %v", k, m[k]))
	}
	return strings.Join(vals, ", ")
}

func rtkStats(raw string) []string {
	var rows []string
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "Total commands:") || strings.HasPrefix(line, "Tokens saved:") || strings.HasPrefix(line, "Efficiency meter:") || strings.HasPrefix(line, "Input tokens:") || strings.HasPrefix(line, "Output tokens:") || strings.HasPrefix(line, "Total exec time:") || strings.HasPrefix(line, "Excluded:") {
			rows = append(rows, line)
		}
	}
	if len(rows) == 0 {
		return []string{statusInfo("unavailable — no recognized stats output")}
	}
	return rows
}
