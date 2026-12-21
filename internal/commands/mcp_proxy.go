package commands

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HoangP8/tokless/internal/util"
)

// runMcpProxy spawns the MCP server as a child and proxies stdio.
func runMcpProxy(agent, path string, argv, env []string, tool string) int {
	return runMcpProxyAfterStart(agent, path, argv, env, tool, nil)
}

func runMcpProxyIO(agent, path string, argv, env []string, input io.Reader, output, stderr io.Writer, tool string) int {
	return runMcpProxyIOAfterStart(agent, path, argv, env, input, output, stderr, tool, nil)
}

func runMcpProxyAfterStart(agent, path string, argv, env []string, tool string, afterStart func()) int {
	return runMcpProxyIOAfterStart(agent, path, argv, env, os.Stdin, os.Stdout, os.Stderr, tool, afterStart)
}

func runMcpProxyIOAfterStart(agent, path string, argv, env []string, input io.Reader, output, stderr io.Writer, tool string, afterStart func()) int {
	exe, args := resolveMcpCommand(path, argv)
	cmd := exec.Command(exe, args...)
	util.PrepareCommandForTreeKill(cmd)
	prepareCmdShim(cmd)
	util.HideWindow(cmd) // MCP server child, often a cmd /c shim; stdio is piped
	cmd.Env = mcpChildEnv(env)
	cmd.Stderr = stderr
	if allowed := mcpToolPolicies[tool]; len(allowed) > 0 {
		return runBoundedMcpProxy(cmd, input, output, allowed, mcpInitializeInstructions(tool, env), afterStart)
	}
	cmd.Stdin = input
	cmd.Stdout = output
	if !startMcpChild(cmd) {
		return 1
	}
	defer activeMcpChild.Store(nil)
	if afterStart != nil {
		afterStart()
	}
	return waitExit(cmd)
}

// contextModeTools is the union allowlist across versions.
var contextModeTools = []string{
	"ctx_batch_execute",
	"ctx_batch",
	"ctx_execute",
	"ctx_execute_file",
	"ctx_index",
	"ctx_search",
	"ctx_fetch_and_index",
}

var codegraphTools = []string{
	"codegraph_explore",
}

var mcpToolPolicies = map[string][]string{
	"context-mode": contextModeTools,
	"codegraph":    codegraphTools,
}

// mcpInitializeInstructions returns the instructions override for a bounded proxy tool.
func mcpInitializeInstructions(tool string, env []string) func() string {
	switch tool {
	case "context-mode", "codegraph":
		return func() string { return "" }
	default:
		return nil
	}
}

// activeMcpChild is the proxy's server while it runs, so a signal handler can
// kill its process tree before exiting. mcpSpawnMu closes the window between
// Start and Store when a signal arrives during spawn.
var (
	activeMcpChild atomic.Pointer[exec.Cmd]
	mcpSpawnMu     sync.Mutex
	mcpSignalSeen  bool
)

func startMcpChild(cmd *exec.Cmd) bool {
	mcpSpawnMu.Lock()
	defer mcpSpawnMu.Unlock()
	if mcpSignalSeen {
		return false
	}
	if err := cmd.Start(); err != nil {
		return false
	}
	activeMcpChild.Store(cmd)
	return true
}

var mcpShutdownGrace = 5 * time.Second

func waitExitGrace(cmd *exec.Cmd) int {
	done := make(chan int, 1)
	go func() { done <- waitExit(cmd) }()
	select {
	case code := <-done:
		return code
	case <-time.After(mcpShutdownGrace):
		util.KillProcessTree(cmd)
		return <-done
	}
}

// runBoundedMcpProxy forwards MCP traffic unchanged except an explicit tool allowlist.
func runBoundedMcpProxy(cmd *exec.Cmd, input io.Reader, output io.Writer, allowed []string, instructions func() string, afterStart func()) int {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return 1
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return 1
	}
	if !startMcpChild(cmd) {
		return 1
	}
	defer activeMcpChild.Store(nil)
	if afterStart != nil {
		afterStart()
	}
	listIDs := &mcpRequestIDs{}
	lockedOutput := &mcpLockedWriter{writer: output}
	inputDone := make(chan error, 1)
	go func() {
		defer stdin.Close()
		inputDone <- scanMcpInput(input, stdin, lockedOutput, listIDs, allowed)
	}()
	outputErr := scanMcpOutput(stdout, lockedOutput, listIDs, allowed, instructions)
	_ = stdin.Close() // Upstream EOF must not wait for a client that keeps stdin open.
	code := waitExitGrace(cmd)
	if outputErr != nil || code != 0 {
		return 1
	}
	select {
	case err := <-inputDone:
		if err != nil {
			return 1
		}
	default:
	}
	return 0
}

type mcpRequestIDs struct {
	mu       sync.RWMutex
	initIDs  map[string]bool
	degraded bool
}

func (ids *mcpRequestIDs) setDegraded() {
	ids.mu.Lock()
	ids.degraded = true
	ids.mu.Unlock()
}

func (ids *mcpRequestIDs) isDegraded() bool {
	ids.mu.RLock()
	defer ids.mu.RUnlock()
	return ids.degraded
}

// contextModeDoctorTool is the only tool context-mode exposes on a too-old Node.
const contextModeDoctorTool = "ctx_doctor"

type mcpLockedWriter struct {
	mu     sync.Mutex
	writer io.Writer
}

func (w *mcpLockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.writer.Write(p)
}

func (w *mcpLockedWriter) writeMCPMessage(framing mcpFraming, message []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return writeMCPMessageUnlocked(w.writer, framing, message)
}

const maxMCPMessageSize = 64 << 20

type mcpFraming int

const (
	mcpNDJSON mcpFraming = iota
	mcpContentLength
)

func scanMcpInput(input io.Reader, upstream, output io.Writer, listIDs *mcpRequestIDs, allowed []string) error {
	reader := bufio.NewReader(input)
	for {
		line, framing, err := readMCPMessage(reader)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		trimmed := bytes.TrimSpace(line)
		if bytes.HasPrefix(trimmed, []byte("[")) {
			if err := writeMCPMessage(output, framing, mcpInvalidRequestResponse()); err != nil {
				return err
			}
			continue
		}
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		if len(trimmed) == 0 || trimmed[0] != '{' || json.Unmarshal(line, &request) != nil {
			if rawID := mcpResponseID(line); rawID != nil {
				if err := writeMCPMessage(output, framing, mcpParseErrorResponse(rawID)); err != nil {
					return err
				}
			}
			continue
		}
		if id, ok := canonicalMCPID(request.ID); ok {
			if request.Method == "initialize" {
				listIDs.mu.Lock()
				if listIDs.initIDs == nil {
					listIDs.initIDs = map[string]bool{}
				}
				listIDs.initIDs[id] = true
				listIDs.mu.Unlock()
			}
		}
		if request.Method == "tools/call" && !isAllowedMcpTool(request.Params.Name, allowed) &&
			!(request.Params.Name == contextModeDoctorTool && listIDs.isDegraded()) {
			if _, ok := canonicalMCPID(request.ID); ok {
				if err := writeMCPMessage(output, framing, mcpToolDeniedResponse(request.ID, request.Params.Name)); err != nil {
					return err
				}
			}
			continue
		}
		if err := writeMCPMessage(upstream, framing, line); err != nil {
			return err
		}
	}
}

// isValidMCPMessageObject returns true only for a single well-formed JSON object.
func isValidMCPMessageObject(line []byte) bool {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return false
	}
	var obj map[string]json.RawMessage
	return json.Unmarshal(line, &obj) == nil
}

func scanMcpOutput(upstream io.Reader, output io.Writer, listIDs *mcpRequestIDs, allowed []string, instructions func() string) error {
	reader := bufio.NewReader(upstream)
	for {
		line, framing, err := readMCPMessage(reader)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if !isValidMCPMessageObject(line) {
			continue
		}
		if bytes.Contains(line, []byte(`"tools"`)) && filterMcpTools(line) {
			var degraded bool
			line, degraded = filterMcpToolsResponseDegraded(line, allowed)
			if degraded {
				listIDs.setDegraded()
			}
		}
		if instructions != nil && bytes.Contains(line, []byte(`"protocolVersion"`)) {
			if id, ok := canonicalMCPID(mcpResponseID(line)); ok && mcpInitIDMatches(listIDs, id) {
				if rewritten, ok := rewriteMcpInstructions(line, instructions()); ok {
					line = rewritten
				}
			}
		}
		if err := writeMCPMessage(output, framing, line); err != nil {
			return err
		}
	}
}

func mcpResponseID(line []byte) json.RawMessage {
	var response struct {
		ID json.RawMessage `json:"id"`
	}
	if json.Unmarshal(line, &response) != nil {
		return nil
	}
	return response.ID
}

func mcpInitIDMatches(listIDs *mcpRequestIDs, id string) bool {
	listIDs.mu.RLock()
	defer listIDs.mu.RUnlock()
	return listIDs.initIDs[id]
}

func rewriteMcpInstructions(line []byte, instructions string) ([]byte, bool) {
	var response map[string]json.RawMessage
	if json.Unmarshal(line, &response) != nil {
		return nil, false
	}
	var result map[string]json.RawMessage
	if json.Unmarshal(response["result"], &result) != nil {
		return nil, false
	}
	// Only initialize results carry protocolVersion; guards null results and id reuse.
	if _, ok := result["protocolVersion"]; !ok {
		return nil, false
	}
	encoded, err := json.Marshal(instructions)
	if err != nil {
		return nil, false
	}
	result["instructions"] = encoded
	response["result"], _ = json.Marshal(result)
	out, err := json.Marshal(response)
	if err != nil {
		return nil, false
	}
	return out, true
}

func filterMcpTools(line []byte) bool {
	if !bytes.Contains(line, []byte(`"tools"`)) {
		return false
	}
	var response map[string]json.RawMessage
	if json.Unmarshal(line, &response) != nil {
		return false
	}
	if _, hasResult := response["result"]; hasResult {
		var result map[string]json.RawMessage
		if json.Unmarshal(response["result"], &result) != nil {
			return false
		}
		if _, hasTools := result["tools"]; hasTools {
			return true
		}
	}
	return false
}

func canonicalMCPID(id json.RawMessage) (string, bool) {
	if len(id) == 0 || bytes.Equal(bytes.TrimSpace(id), []byte("null")) || !json.Valid(id) {
		return "", false
	}
	var value any
	decoder := json.NewDecoder(bytes.NewReader(id))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return "", false
	}
	switch value := value.(type) {
	case string:
		return "string:" + value, true
	case json.Number:
		return canonicalMCPNumber(value.String())
	default:
		return "", false
	}
}

// canonicalMCPNumber returns a decimal coefficient and base-10 exponent.
func canonicalMCPNumber(number string) (string, bool) {
	sign := ""
	if number[0] == '-' {
		sign, number = "-", number[1:]
	}
	exponent := 0
	if index := strings.IndexAny(number, "eE"); index >= 0 {
		parsed, err := strconv.Atoi(number[index+1:])
		if err != nil {
			return "", false
		}
		exponent, number = parsed, number[:index]
	}
	if index := strings.IndexByte(number, '.'); index >= 0 {
		exponent -= len(number) - index - 1
		number = number[:index] + number[index+1:]
	}
	number = strings.TrimLeft(number, "0")
	if number == "" {
		return "number:0", true
	}
	for strings.HasSuffix(number, "0") {
		number = number[:len(number)-1]
		exponent++
	}
	return "number:" + sign + number + "e" + strconv.Itoa(exponent), true
}

func isAllowedMcpTool(name string, allowedTools []string) bool {
	for _, allowed := range allowedTools {
		if name == allowed {
			return true
		}
	}
	return false
}

func mcpToolDeniedResponse(id json.RawMessage, name string) []byte {
	responseID := json.RawMessage("null")
	if _, ok := canonicalMCPID(id); ok {
		responseID = id
	}
	response, _ := json.Marshal(struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Error   struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}{JSONRPC: "2.0", ID: responseID, Error: struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}{Code: -32601, Message: fmt.Sprintf("tool %q is not available", name)}})
	return response
}

func mcpInvalidRequestResponse() []byte {
	return []byte(`{"jsonrpc":"2.0","id":null,"error":{"code":-32600,"message":"JSON-RPC batches are not supported"}}`)
}

func mcpParseErrorResponse(id json.RawMessage) []byte {
	responseID := json.RawMessage("null")
	if _, ok := canonicalMCPID(id); ok {
		responseID = id
	}
	response, _ := json.Marshal(struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Error   struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}{JSONRPC: "2.0", ID: responseID, Error: struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}{Code: -32700, Message: "Parse error"}})
	return response
}

func readMCPMessage(reader *bufio.Reader) ([]byte, mcpFraming, error) {
	line, err := readMCPLine(reader)
	if err != nil {
		return nil, mcpNDJSON, err
	}
	if !strings.EqualFold(strings.SplitN(string(line), ":", 2)[0], "Content-Length") {
		return line, mcpNDJSON, nil
	}
	parts := strings.SplitN(string(line), ":", 2)
	if len(parts) != 2 {
		return nil, mcpContentLength, fmt.Errorf("invalid Content-Length header")
	}
	length, err := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
	if err != nil || length < 0 || length > maxMCPMessageSize {
		return nil, mcpContentLength, fmt.Errorf("invalid Content-Length")
	}
	for {
		header, err := readMCPLine(reader)
		if err != nil {
			return nil, mcpContentLength, err
		}
		if len(header) == 0 {
			break
		}
	}
	message := make([]byte, length)
	if _, err := io.ReadFull(reader, message); err != nil {
		return nil, mcpContentLength, err
	}
	return message, mcpContentLength, nil
}

func readMCPLine(reader *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		part, err := reader.ReadSlice('\n')
		if len(line)+len(part) > maxMCPMessageSize+1 {
			return nil, fmt.Errorf("MCP message exceeds %d bytes", maxMCPMessageSize)
		}
		line = append(line, part...)
		if err == nil {
			break
		}
		if err != bufio.ErrBufferFull {
			return nil, err
		}
	}
	line = bytes.TrimSuffix(line, []byte("\n"))
	line = bytes.TrimSuffix(line, []byte("\r"))
	if len(line) > maxMCPMessageSize {
		return nil, fmt.Errorf("MCP message exceeds %d bytes", maxMCPMessageSize)
	}
	return line, nil
}

func writeMCPMessage(writer io.Writer, framing mcpFraming, message []byte) error {
	if len(message) > maxMCPMessageSize {
		return fmt.Errorf("MCP message exceeds %d bytes", maxMCPMessageSize)
	}
	if writer, ok := writer.(*mcpLockedWriter); ok {
		return writer.writeMCPMessage(framing, message)
	}
	return writeMCPMessageUnlocked(writer, framing, message)
}

func writeMCPMessageUnlocked(writer io.Writer, framing mcpFraming, message []byte) error {
	if framing == mcpContentLength {
		_, err := fmt.Fprintf(writer, "Content-Length: %d\r\n\r\n", len(message))
		if err != nil {
			return err
		}
		_, err = writer.Write(message)
		return err
	}
	_, err := writer.Write(append(append([]byte(nil), message...), '\n'))
	return err
}

func filterMcpToolsResponse(line []byte, allowedTools []string) []byte {
	out, _ := filterMcpToolsResponseDegraded(line, allowedTools)
	return out
}

// filterMcpToolsResponseDegraded also reports whether only ctx_doctor survived.
func filterMcpToolsResponseDegraded(line []byte, allowedTools []string) ([]byte, bool) {
	var response map[string]json.RawMessage
	if json.Unmarshal(line, &response) != nil {
		return line, false
	}
	var result map[string]json.RawMessage
	if json.Unmarshal(response["result"], &result) != nil {
		return line, false
	}
	var tools []json.RawMessage
	if json.Unmarshal(result["tools"], &tools) != nil {
		return line, false
	}
	byName := make(map[string]json.RawMessage, len(tools))
	for _, tool := range tools {
		var item struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(tool, &item) == nil {
			byName[item.Name] = tool
		}
	}
	keep := allowedTools
	degraded := false
	if _, hasDoctor := byName[contextModeDoctorTool]; hasDoctor && isContextModeAllowlist(allowedTools) {
		degraded = true
		for _, name := range allowedTools {
			if _, ok := byName[name]; ok {
				degraded = false
				break
			}
		}
		if degraded {
			keep = []string{contextModeDoctorTool}
		}
	}
	// Allowlisted names absent upstream stay hidden so text references are scrubbed.
	allowedSet := make(map[string]bool, len(keep))
	for _, name := range keep {
		if _, ok := byName[name]; ok {
			allowedSet[name] = true
		}
	}
	hidden := buildHiddenToolNames(byName, allowedSet, staticToolUniverse(allowedTools))
	filtered := make([]json.RawMessage, 0, len(keep))
	for _, name := range keep {
		if tool, ok := byName[name]; ok {
			if len(hidden) > 0 {
				tool = scrubHiddenToolNames(tool, name, hidden)
			}
			if name == "codegraph_explore" {
				tool = compactCodegraphExploreSchema(tool)
			} else {
				tool = compactContextModeSchema(name, tool)
			}
			filtered = append(filtered, tool)
		}
	}
	result["tools"], _ = json.Marshal(filtered)
	response["result"], _ = json.Marshal(result)
	filteredResponse, err := json.Marshal(response)
	if err != nil {
		return line, false
	}
	return filteredResponse, degraded
}

func isContextModeAllowlist(allowed []string) bool {
	return len(allowed) == len(contextModeTools) && stringSubset(allowed, contextModeTools)
}

// staticToolUniverses lists the full known upstream tool names for each bounded
// proxy. It supplements names derived from the current response.
var staticToolUniverses = []struct {
	tool  string
	names []string
}{
	{"context-mode", []string{
		"ctx_execute", "ctx_execute_file", "ctx_batch_execute", "ctx_batch", "ctx_search",
		"ctx_index", "ctx_fetch_and_index", "ctx_stats", "ctx_doctor",
		"ctx_upgrade", "ctx_insight", "ctx_purge", "ctx_resume",
	}},
	{"codegraph", []string{
		"codegraph_explore", "codegraph_search", "codegraph_context",
		"codegraph_callers", "codegraph_callees", "codegraph_impact",
		"codegraph_node", "codegraph_files", "codegraph_proof", "codegraph_status",
	}},
}

func compactCodegraphExploreSchema(tool json.RawMessage) json.RawMessage {
	var node map[string]any
	if err := json.Unmarshal(tool, &node); err != nil {
		return tool
	}
	if desc, ok := node["description"].(string); ok && len(desc) > 160 {
		node["description"] = "Query the indexed AST graph by symbol/file names or question; returns verbatim line-numbered source, call paths, and blast radius."
	}
	if schema, ok := node["inputSchema"].(map[string]any); ok {
		if props, ok := schema["properties"].(map[string]any); ok {
			short := map[string]string{
				"query":       "Symbol names, file paths, flow endpoints, or short question to explore.",
				"maxFiles":    "Source file limit (1-20). Use 1 for one symbol's implementation; omit for cross-file queries.",
				"projectPath": "Workspace root path (omit unless querying another project).",
			}
			for key, replacement := range short {
				if prop, ok := props[key].(map[string]any); ok {
					if d, ok := prop["description"].(string); ok && len(d) > 100 {
						prop["description"] = replacement
					}
				}
			}
		}
	}
	out, err := json.Marshal(node)
	if err != nil {
		return tool
	}
	return out
}

func compactContextModeSchema(name string, tool json.RawMessage) json.RawMessage {
	short := map[string]string{
		"ctx_execute": "Run shell/script code in a sandbox; only stdout/stderr enters context. Use file param to filter large files.",
		"ctx_batch":   "Run multiple independent read-only shell commands and search queries in one call.",
		"ctx_index":   "Index text, files, or URLs into the local FTS knowledge base for ctx_search.",
		"ctx_search":  "Search previously indexed sources in the local FTS knowledge base.",
	}
	replacement, ok := short[name]
	if !ok {
		return tool
	}
	var node map[string]any
	if err := json.Unmarshal(tool, &node); err != nil {
		return tool
	}
	desc, ok := node["description"].(string)
	if !ok || len(desc) <= 200 {
		return tool
	}
	node["description"] = replacement
	out, err := json.Marshal(node)
	if err != nil {
		return tool
	}
	return out
}

// staticToolUniverse returns the static name set for the bounded proxy whose
// allowlist contains all of allowed, or nil when no proxy matches.
func staticToolUniverse(allowed []string) []string {
	if len(allowed) == 0 {
		return nil
	}
	for _, universe := range staticToolUniverses {
		if stringSubset(allowed, universe.names) {
			return universe.names
		}
	}
	return nil
}

func stringSubset(subset, superset []string) bool {
	set := make(map[string]bool, len(superset))
	for _, name := range superset {
		set[name] = true
	}
	for _, name := range subset {
		if !set[name] {
			return false
		}
	}
	return true
}

// buildHiddenToolNames returns the set of names present upstream or in the
// static universe that are NOT in the allowlist, sorted longest-first so that
// prefix names don't shadow longer names during regex alternation.
func buildHiddenToolNames(byName map[string]json.RawMessage, allowed map[string]bool, universe []string) []string {
	set := make(map[string]bool, len(byName)+len(universe))
	for name := range byName {
		if !allowed[name] {
			set[name] = true
		}
	}
	for _, name := range universe {
		if !allowed[name] {
			set[name] = true
		}
	}
	hidden := make([]string, 0, len(set))
	for name := range set {
		hidden = append(hidden, name)
	}
	sort.Slice(hidden, func(i, j int) bool { return len(hidden[i]) > len(hidden[j]) })
	return hidden
}

// scrubHiddenToolNames deletes occurrences of hidden tool names from all
// free-text string fields and object keys of the kept tool, leaving the tool's
// own "name" field intact.
func scrubHiddenToolNames(tool json.RawMessage, ownName string, hidden []string) json.RawMessage {
	var node any
	if err := json.Unmarshal(tool, &node); err != nil {
		return tool
	}
	node = scrubJSONStrings(node, hiddenToolRegexp(hidden), ownName)
	out, err := json.Marshal(node)
	if err != nil {
		return tool
	}
	return out
}

// scrubJSONStrings walks the decoded JSON tree and replaces hidden tool name
// occurrences in all string values and object keys, except the value of a
// "name" key matching ownName.
func scrubJSONStrings(node any, re *regexp.Regexp, ownName string) any {
	switch v := node.(type) {
	case string:
		if !re.MatchString(v) {
			return v
		}
		cleaned := re.ReplaceAllString(v, "")
		return strings.TrimSpace(strings.Join(strings.Fields(cleaned), " "))
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, val := range v {
			if key == "name" {
				if s, ok := val.(string); ok && s == ownName {
					out[key] = val
					continue
				}
			}
			out[re.ReplaceAllString(key, "")] = scrubJSONStrings(val, re, ownName)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, val := range v {
			out[i] = scrubJSONStrings(val, re, ownName)
		}
		return out
	default:
		return node
	}
}

// hiddenToolRegexp builds a single regex matching any hidden name as a whole word.
func hiddenToolRegexp(hidden []string) *regexp.Regexp {
	parts := make([]string, len(hidden))
	for i, name := range hidden {
		parts[i] = `\b` + regexp.QuoteMeta(name) + `\b`
	}
	return regexp.MustCompile(strings.Join(parts, "|"))
}

func mcpChildEnv(env []string) []string {
	return env
}

// --- non-antigravity pass-through ---

func resolveMcpCommand(path string, argv []string) (string, []string) {
	if util.IsNodeShebangScript(path) {
		if bun := util.BunFallback(); bun != "" {
			return bun, append([]string{path}, argv[1:]...)
		}
		if nodePath, err := exec.LookPath("node"); err == nil {
			return nodePath, append([]string{path}, argv[1:]...)
		}
	}
	if runtime.GOOS == "windows" {
		if exe, args, ok := resolveWindowsBatchToNode(path, argv); ok {
			return exe, args
		}
	}
	return path, normalizedCmdBatchArgs(path, argv[1:], runtime.GOOS == "windows")
}

var reNpmBatchTarget = regexp.MustCompile(`(?i)(?:%_prog%|%NODE_EXE%|node(?:\.exe)?)"?\s+"([^"]+\.(?:js|mjs|cjs))"`)

func resolveWindowsBatchToNode(command string, argv []string) (string, []string, bool) {
	base := strings.ToLower(filepath.Base(strings.ReplaceAll(command, "\\", "/")))
	var batchPath string
	var tail []string
	if base == "cmd" || base == "cmd.exe" {
		args := argv
		if len(args) > 0 && strings.EqualFold(args[0], command) {
			args = args[1:]
		}
		if len(args) >= 2 && strings.EqualFold(args[0], "/c") {
			batchPath = args[1]
			if len(args) > 2 {
				tail = args[2:]
			}
		} else {
			return "", nil, false
		}
	} else if ext := strings.ToLower(filepath.Ext(command)); ext == ".cmd" || ext == ".bat" {
		batchPath = command
		args := argv
		if len(args) > 0 && strings.EqualFold(args[0], command) {
			args = args[1:]
		}
		tail = args
	} else {
		return "", nil, false
	}

	content, err := os.ReadFile(batchPath)
	if err != nil {
		return "", nil, false
	}
	m := reNpmBatchTarget.FindSubmatch(content)
	if m == nil {
		return "", nil, false
	}
	relJS := string(m[1])
	relJS = strings.ReplaceAll(relJS, "%dp0%\\", "")
	relJS = strings.ReplaceAll(relJS, "%~dp0\\", "")
	relJS = strings.ReplaceAll(relJS, "%dp0%/", "")
	relJS = strings.ReplaceAll(relJS, "%~dp0/", "")
	targetJS := filepath.Join(filepath.Dir(batchPath), filepath.FromSlash(relJS))
	if !util.Exists(targetJS) {
		return "", nil, false
	}

	nodeExe := util.ResolveNodeBinary()
	if nodeExe == "" {
		if lp, err := exec.LookPath("node"); err == nil {
			nodeExe = lp
		} else {
			return "", nil, false
		}
	}
	return nodeExe, append([]string{targetJS}, tail...), true
}

func normalizedCmdBatchArgs(command string, args []string, windows bool) []string {
	out := append([]string(nil), args...)
	base := strings.ToLower(filepath.Base(strings.ReplaceAll(command, "\\", "/")))
	if !windows || (base != "cmd" && base != "cmd.exe") || len(out) < 2 || !strings.EqualFold(out[0], "/c") {
		return out
	}
	ext := strings.ToLower(filepath.Ext(strings.ReplaceAll(out[1], "\\", "/")))
	if ext == ".cmd" || ext == ".bat" {
		out[1] = strings.ReplaceAll(out[1], "/", "\\")
	}
	return out
}

func waitExit(cmd *exec.Cmd) int {
	err := cmd.Wait()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			return exitErr.ExitCode()
		}
		return 1
	}
	return 0
}
