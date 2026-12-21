package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/HoangP8/tokless/internal/agents"
	"github.com/HoangP8/tokless/internal/util"
)

// InstructionPath returns the path to the agent's instructions/markdown file.
func InstructionPath(agent string) string {
	return instructionPath(agent)
}

func instructionPath(agent string) string {
	switch agent {
	case "claude":
		return util.ClaudeCodePaths().Instructions
	case "opencode":
		return util.OpenCodePathsResolved().Instructions
	case "opencode2":
		return util.OpenCodePathsV2().Instructions
	case "codex":
		return util.CodexPathsResolved().Instructions
	case "antigravity":
		return util.AntigravityPathsResolved().Instructions
	case "copilot":
		return util.CopilotPathsResolved().Instructions
	case "droid":
		return filepath.Join(util.Home(), ".factory", "AGENTS.md")
	case "pi":
		return filepath.Join(agents.PiAgentDirResolved(), "AGENTS.md")
	case "omp":
		return filepath.Join(agents.OmpAgentDirResolved(), "AGENTS.md")
	case "grok":
		return agents.GrokInstructionsFile()
	case "cline":
		return agents.ClineInstructionsPath()
	case "kimi":
		return util.KimiPathsResolved().Instructions
	case "zcode":
		return util.ZcodePathsResolved().Instructions
	case "dsh":
		return agents.DshInstructionsFile()
	case "amp":
		return util.AmpPathsResolved().Instructions
	}
	return ""
}

// legacyBlockHeadings lists old sections removed by unified-body migration.
var legacyBlockHeadings = []string{
	"## Process Noise",
	"## Principles",
	"## 1. Principles",
	"## Principles (craft) →",
	"## Principles (craft)",
	"## Response Style (caveman)",
	"## 2. Response Style",
	"## Response Style",
	"## Style",
	"## Caveman Style",
	"## Caveman",
	"## Voice (caveman)",
	"## Build Discipline (ponytail)",
	"## 3. Build Discipline",
	"## Build Discipline",
	"## Build Less",
	"## Ponytail",
	"## Ponytail: Build Less",
	"## Reuse Ladder (ponytail)",
	"## Lazy Ladder (ponytail)",
	"## Project Memory (projectmem)",
	"## Project Memory",
}

var legacyFences = [][2]string{
	{"<!-- caveman-begin -->", "<!-- caveman-end -->"},
	{"<!-- ponytail-begin -->", "<!-- ponytail-end -->"},
	{"<!-- principles-begin -->", "<!-- principles-end -->"},
	{"<!-- projectmem-begin -->", "<!-- projectmem-end -->"},
	{"<!-- CODEGRAPH_START -->", "<!-- CODEGRAPH_END -->"},
	{"<!-- CONTEXT-MODE_START -->", "<!-- CONTEXT-MODE_END -->"},
	{"<!-- tokless:owners=", ""},
}

var instructionConflict = struct {
	autoAppend bool
	appendAll  bool
	skipped    map[string]bool
}{skipped: map[string]bool{}}

func ConfigureInstructionConflicts(autoAppend bool) {
	instructionConflict.autoAppend = autoAppend
	instructionConflict.appendAll = false
	instructionConflict.skipped = map[string]bool{}
}

func stripLegacyFences(raw string) string {
	raw = strings.TrimLeft(raw, "\uFEFF")
	for _, f := range legacyFences {
		if f[1] == "" {
			for {
				i := strings.Index(raw, f[0])
				if i < 0 {
					break
				}
				j := strings.Index(raw[i:], " -->")
				if j < 0 {
					raw = raw[:i]
					break
				}
				j += i + len(" -->")
				for j < len(raw) && raw[j] == '\n' {
					j++
				}
				raw = raw[:i] + raw[j:]
			}
			continue
		}
		for {
			i := strings.Index(raw, f[0])
			if i < 0 {
				break
			}
			j := strings.Index(raw[i:], f[1])
			if j < 0 {
				break
			}
			j = i + j + len(f[1])
			if i > 0 && raw[i-1] == '\n' {
				i--
			}
			for j < len(raw) && raw[j] == '\n' {
				j++
			}
			raw = raw[:i] + raw[j:]
		}
	}
	return raw
}

func stripLegacy(raw string) string {
	raw = stripLegacyFences(raw)
	for _, h := range legacyBlockHeadings {
		raw = stripLegacyHeading(raw, h)
	}
	return raw
}

func stripLegacyForBlock(raw string) string {
	return stripLegacyFences(raw)
}

// stripLegacyHeading removes a `## Heading` block and surrounding blank lines.
func stripLegacyHeading(raw, heading string) string {
	searchFrom := 0
	for {
		idx := strings.Index(raw[searchFrom:], heading)
		if idx < 0 {
			return raw
		}
		i := searchFrom + idx
		after := i + len(heading)
		lineStart := i == 0 || raw[i-1] == '\n'
		lineEnd := after == len(raw) || raw[after] == '\n' || raw[after] == '\r'
		if !lineStart || !lineEnd {
			searchFrom = after
			continue
		}
		start := i
		// forward to end of block: next `## ` line or EOF
		end := len(raw)
		rest := raw[after:]
		for k := 0; k < len(rest); k++ {
			if rest[k] == '\n' {
				peek := rest[k+1:]
				if strings.HasPrefix(peek, "## ") {
					end = after + k + 1
					break
				}
			}
		}
		// trim trailing blank lines from the removed range
		for end > start && (raw[end-1] == '\n' || raw[end-1] == ' ') {
			if raw[end-1] == '\n' {
				end--
			} else {
				// collapse spaces into a single trim pass
				break
			}
		}
		// also trim one preceding blank line so we don't leave a gap
		if start > 0 && raw[start-1] == '\n' {
			peek := start - 2
			for peek > 0 && raw[peek] == '\n' {
				peek--
			}
			if peek >= 0 {
				start = peek + 1
			}
		}
		raw = raw[:start] + raw[end:]
		searchFrom = start
	}
}

// fileParts splits raw into head, managed sections, and tail.
func fileParts(raw string) (head []string, blocks []managedSection, tail []string) {
	lines := strings.Split(strings.ReplaceAll(raw, "\r", ""), "\n")
	inFence := false
	lastEnd := 0
	first := true
	for i := 0; i < len(lines); {
		if isFenceLine(lines[i]) {
			inFence = !inFence
			i++
			continue
		}
		if !inFence {
			if owner := ownerOf(lines[i]); owner != "" {
				if n, ok := matchManagedAt(lines, i, owner); ok {
					if first {
						head = append([]string(nil), lines[:i]...)
						first = false
					} else if gap := lines[lastEnd:i]; strings.TrimSpace(strings.Join(gap, "\n")) != "" {
						tail = appendTailSegment(tail, gap)
					}
					blocks = append(blocks, managedSection{owner: owner, lines: lines[i : i+n]})
					i += n
					lastEnd = i
					continue
				}
			}
		}
		i++
	}
	if first {
		return lines, nil, nil
	}
	if rest := lines[lastEnd:]; strings.TrimSpace(strings.Join(rest, "\n")) != "" {
		tail = appendTailSegment(tail, rest)
	}
	return head, blocks, tail
}

func matchManagedAt(lines []string, start int, owner string) (int, bool) {
	joined := strings.Join(lines[start:], "\n")
	texts := append([]string(nil), util.ManagedSectionTexts(owner)...)
	sort.Slice(texts, func(i, j int) bool { return len(texts[i]) > len(texts[j]) })
	for _, known := range texts {
		if known == "" {
			continue
		}
		if joined == known || strings.HasPrefix(joined, known+"\n") {
			return strings.Count(known, "\n") + 1, true
		}
		// Match legacy heading with exact managed body (e.g. "## Style\n<caveman body>").
		if _, body, ok := strings.Cut(known, "\n"); ok {
			cand := lines[start] + "\n" + body
			if joined == cand || strings.HasPrefix(joined, cand+"\n") {
				return strings.Count(cand, "\n") + 1, true
			}
		}
	}
	// Keep loose matching only for tool-specific headings (e.g. remove_test.go & legacy arrow fixtures).
	if owner != "codegraph" && owner != "context-mode" {
		return 0, false
	}
	inFence := false
	for i := start + 1; i < len(lines); i++ {
		if isFenceLine(lines[i]) {
			inFence = !inFence
			continue
		}
		if !inFence && (strings.HasPrefix(lines[i], "## ") || strings.HasPrefix(lines[i], "# ")) {
			return i - start, true
		}
	}
	return len(lines) - start, true
}

func appendTailSegment(tail, seg []string) []string {
	if len(tail) == 0 {
		return append([]string(nil), seg...)
	}
	trimmedTail := strings.TrimRight(strings.Join(tail, "\n"), "\n")
	trimmedSeg := strings.TrimLeft(strings.Join(seg, "\n"), "\n")
	if trimmedTail == "" {
		return append([]string(nil), seg...)
	}
	if trimmedSeg == "" {
		return tail
	}
	return strings.Split(trimmedTail+"\n\n"+trimmedSeg, "\n")
}

func restoreEOL(s string, crlf bool) string {
	if !crlf {
		return s
	}
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\n", "\r\n")
}

func isFenceLine(line string) bool {
	t := strings.TrimSpace(line)
	return strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~")
}

type managedSection struct {
	owner string
	lines []string
}

func joinManagedBlocks(blocks []managedSection) string {
	var all []string
	for _, b := range blocks {
		all = append(all, b.lines...)
	}
	return strings.Join(all, "\n")
}

func blocksFromLines(lines []string) []managedSection {
	var out []managedSection
	var cur *managedSection
	for _, line := range lines {
		if o := ownerOf(line); o != "" {
			if cur != nil {
				out = append(out, *cur)
			}
			cur = &managedSection{owner: o, lines: []string{line}}
			continue
		}
		if cur != nil {
			cur.lines = append(cur.lines, line)
		}
	}
	if cur != nil {
		out = append(out, *cur)
	}
	return out
}

// ownerOf returns owner id for a known heading.
func ownerOf(line string) string {
	line = strings.TrimRight(line, "\r")
	for _, o := range util.ToklessOwners {
		for _, marker := range util.SectionMarkers(o) {
			if line == marker {
				return o
			}
		}
	}
	return ""
}

// WriteOwner wires owner into the agent's unified body. Idempotent.
func WriteOwner(agent, owner string) bool {
	path := instructionPath(agent)
	if path == "" {
		return false
	}
	_ = util.EnsureDir(filepath.Dir(path))
	cur, _ := util.ReadFileSafe(path)
	return writeOwnerInPath(path, cur, owner)
}

// RemoveOwner removes owner's section; removes file when empty.
func RemoveOwner(agent, owner string) {
	_ = RemoveOwnerSafe(agent, owner)
}

func RemoveOwnerSafe(agent, owner string) error {
	path := instructionPath(agent)
	if path == "" {
		return fmt.Errorf("no instruction path for agent %s", agent)
	}
	cur, ok := util.ReadFileSafe(path)
	if !ok {
		return nil
	}
	return removeOwnerInPath(path, cur, owner)
}

// HasOwner reports whether owner appears in the managed body.
func HasOwner(agent, owner string) bool {
	path := instructionPath(agent)
	if path == "" {
		return false
	}
	raw, ok := util.ReadFileSafe(path)
	if !ok {
		return false
	}
	return hasOwnerInRaw(raw, owner)
}

func writeOwnerInPath(path, cur, owner string) bool {
	write := func(content string) error {
		if agentPathIsCopilotProject(path) {
			return agents.WriteCopilotProjectFile(path, content)
		}
		return util.WriteFile(path, content)
	}
	crlf := strings.Contains(cur, "\r\n")
	curNorm := strings.ReplaceAll(cur, "\r\n", "\n")
	cleaned := stripLegacyForBlock(curNorm)
	head, blocks, tail := fileParts(cleaned)
	if len(blocks) > 0 {
		head = stripIndexPreamble(head)
	}
	owners := ownersFromBlocks(blocks)
	if len(owners) == 0 && strings.TrimSpace(strings.Join(head, "\n")) != "" {
		switch instructionConflictChoice(path) {
		case "skip":
			return false
		case "overwrite":
			cleaned = ""
			head, blocks, tail = fileParts(cleaned)
			owners = ownersFromBlocks(blocks)
		}
	}
	if containsOwner(owners, owner) {
		sortOwnersByRegistry(owners)
		want := strings.TrimRight(util.ToklessAgentBody(owners), "\n")
		rendered := restoreEOL(joinFile(head, want, tail), crlf)
		if rendered == cur {
			return false
		}
		return write(rendered) == nil
	}
	owners = append(owners, owner)
	sortOwnersByRegistry(owners)
	body := strings.TrimRight(util.ToklessAgentBody(owners), "\n")
	return write(restoreEOL(joinFile(head, body, tail), crlf)) == nil
}

func instructionConflictChoice(path string) string {
	if instructionConflict.skipped[path] {
		return "skip"
	}
	if instructionConflict.autoAppend || instructionConflict.appendAll || !util.IsInteractive() || !util.StdoutIsTTY() || os.Getenv("TOKLESS_TEST") == "1" {
		return "append"
	}
	fmt.Fprintln(os.Stdout)
	fmt.Fprintln(os.Stdout, "  "+util.C.Yellow(util.Sym.Warn)+" "+path+" already has content.")
	switch util.SelectOne("Handle existing instructions", []util.SelectOption{
		{Value: "overwrite", Label: "Overwrite", Hint: "recommended", Selected: true},
		{Value: "append", Label: "Append"},
	}) {
	case "overwrite":
		return "overwrite"
	}
	return "append"
}

func sortOwnersByRegistry(owners []string) {
	order := make(map[string]int, len(util.ToklessOwners))
	for i, o := range util.ToklessOwners {
		order[o] = i
	}
	sort.Slice(owners, func(i, j int) bool {
		return order[owners[i]] < order[owners[j]]
	})
}

func removeOwnerInPath(path, cur, owner string) error {
	write := func(content string) error {
		if agentPathIsCopilotProject(path) {
			return agents.WriteCopilotProjectFile(path, content)
		}
		return util.WriteFile(path, content)
	}
	crlf := strings.Contains(cur, "\r\n")
	curNorm := strings.ReplaceAll(cur, "\r\n", "\n")
	cleaned := stripLegacyForBlock(curNorm)
	head, blocks, tail := fileParts(cleaned)
	if len(blocks) > 0 {
		head = stripIndexPreamble(head)
	}
	owners := ownersFromBlocks(blocks)
	if !containsOwner(owners, owner) {
		return nil
	}
	kept := make([]string, 0, len(owners))
	for _, o := range owners {
		if o != owner {
			kept = append(kept, o)
		}
	}
	sortOwnersByRegistry(kept)
	if len(kept) == 0 {
		trimmed := stripIndexPreamble(head)
		s := joinFile(trimmed, "", tail)
		if strings.TrimSpace(s) == "" {
			if agentPathIsCopilotProject(path) {
				return agents.ClearCopilotProjectFile(path)
			}
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				return err
			}
			return nil
		}
		return write(restoreEOL(strings.TrimRight(s, "\n")+"\n", crlf))
	}
	body := strings.TrimRight(util.ToklessAgentBody(kept), "\n")
	return write(restoreEOL(joinFile(head, body, tail), crlf))
}

func agentPathIsCopilotProject(path string) bool {
	root, err := filepath.Abs(agents.IdeProjectRoot())
	if err != nil {
		return false
	}
	clean := filepath.Clean(path)
	return filepath.HasPrefix(clean, root+string(os.PathSeparator))
}

// stripIndexPreamble drops exact managed overview preambles (fixed-point).
func stripIndexPreamble(head []string) []string {
	preambles := append([]string(nil), util.ManagedIndexPreambles()...)
	sort.Slice(preambles, func(i, j int) bool { return len(preambles[i]) > len(preambles[j]) })
	normLine := func(idx int, s string) string {
		s = strings.TrimRight(s, "\r")
		if idx == 0 {
			s = strings.TrimLeft(s, "\uFEFF")
		}
		return s
	}
	for {
		changed := false
		for _, p := range preambles {
			p = strings.TrimRight(strings.ReplaceAll(p, "\r\n", "\n"), "\n")
			if p == "" {
				continue
			}
			want := strings.Split(p, "\n")
			if len(want) > len(head) {
				continue
			}
			for i := 0; i <= len(head)-len(want); i++ {
				matched := true
				for j := range want {
					if normLine(i+j, head[i+j]) != want[j] {
						matched = false
						break
					}
				}
				if !matched {
					continue
				}
				if len(want) == 1 && strings.TrimSpace(strings.Join(head[i+1:], "\n")) != "" {
					continue
				}
				before := strings.TrimRight(strings.Join(head[:i], "\n"), "\n")
				after := strings.TrimLeft(strings.Join(head[i+len(want):], "\n"), "\n")
				switch {
				case before == "" && after == "":
					return nil
				case before == "":
					head = strings.Split(after, "\n")
				case after == "":
					head = strings.Split(before, "\n")
				default:
					head = strings.Split(before+"\n\n"+after, "\n")
				}
				changed = true
				break
			}
			if changed {
				break
			}
		}
		if !changed {
			return head
		}
	}
}

// StripLegacyExported exposes stripLegacy for cleanup commands.
func StripLegacyExported(raw string) string {
	return stripLegacy(raw)
}

func writeOwnerAtPath(path, owner string) {
	cur, _ := util.ReadFileSafe(path)
	writeOwnerInPath(path, cur, owner)
}

func hasOwnerAtPath(path, owner string) bool {
	raw, ok := util.ReadFileSafe(path)
	if !ok {
		return false
	}
	return hasOwnerInRaw(raw, owner)
}

func removeOwnerAtPath(path, owner string) {
	cur, ok := util.ReadFileSafe(path)
	if !ok {
		return
	}
	_ = removeOwnerInPath(path, cur, owner)
}

func hasOwnerInRaw(raw, owner string) bool {
	norm := strings.ReplaceAll(raw, "\r\n", "\n")
	cleaned := stripLegacyForBlock(norm)
	_, blocks, _ := fileParts(cleaned)
	for _, b := range blocks {
		if b.owner == owner {
			return true
		}
	}
	return false
}

func ownersFromBlocks(blocks []managedSection) []string {
	var out []string
	for _, b := range blocks {
		out = append(out, b.owner)
	}
	return out
}

func containsOwner(ss []string, want string) bool {
	for _, s := range ss {
		if s == want {
			return true
		}
	}
	return false
}

// joinFile renders head + body + tail into a single markdown file with a
// single blank line between each region.
func joinFile(head []string, body string, tail []string) string {
	headStr := strings.TrimRight(strings.Join(head, "\n"), "\n")
	tailStr := strings.TrimLeft(strings.Join(tail, "\n"), "\n")
	switch {
	case headStr == "" && body == "" && tailStr == "":
		return ""
	case body == "":
		return joinEmpty(headStr, tailStr)
	case headStr == "" && tailStr == "":
		return body + "\n"
	case headStr == "":
		return body + "\n\n" + tailStr
	case tailStr == "":
		return headStr + "\n\n" + body + "\n"
	default:
		return headStr + "\n\n" + body + "\n\n" + tailStr
	}
}

func joinEmpty(head, tail string) string {
	switch {
	case head == "" && tail == "":
		return ""
	case head == "":
		return tail
	case tail == "":
		return head
	default:
		return head + "\n\n" + tail
	}
}

func agentInstructionFile(agent string) string {
	if agent == "kilo" {
		return kiloInstructionsPath()
	}
	return instructionPath(agent)
}

// HasManagedOrLegacyInstructions reports whether agent has any Tokless-managed or legacy section.
func HasManagedOrLegacyInstructions(agent string) bool {
	path := agentInstructionFile(agent)
	if path == "" {
		return false
	}
	raw, ok := util.ReadFileSafe(path)
	if !ok {
		return false
	}
	norm := strings.ReplaceAll(raw, "\r\n", "\n")
	cleaned := stripLegacyForBlock(norm)
	_, blocks, _ := fileParts(cleaned)
	return cleaned != norm || len(blocks) > 0
}

// HasLegacyOwnerMarker reports whether agent's instruction file contains any current or legacy heading for owner.
func HasLegacyOwnerMarker(agent, owner string) bool {
	path := agentInstructionFile(agent)
	if path == "" {
		return false
	}
	raw, ok := util.ReadFileSafe(path)
	return ok && util.SectionPresent(raw, owner)
}

// RefreshExistingInstructionOwners re-renders already-present managed sections from the latest embedded template.
func RefreshExistingInstructionOwners(agent string, filterIDs ...string) bool {
	path := agentInstructionFile(agent)
	if path == "" {
		return false
	}
	raw, ok := util.ReadFileSafe(path)
	if !ok {
		return false
	}
	_, blocks, _ := fileParts(stripLegacyForBlock(strings.ReplaceAll(raw, "\r\n", "\n")))
	owners := ownersFromBlocks(blocks)
	if len(owners) == 0 {
		return false
	}
	if len(filterIDs) > 0 {
		matched := false
		for _, o := range owners {
			for _, id := range filterIDs {
				if o == id {
					matched = true
					break
				}
			}
			if matched {
				break
			}
		}
		if !matched {
			return false
		}
	}
	if agent == "kilo" {
		return kiloWriteOwner(owners[0])
	}
	changed := WriteOwner(agent, owners[0])
	if agent == "copilot" && HasOwner("copilot", owners[0]) {
		agents.SyncCopilotIdeInstructions()
	}
	return changed
}
