# Agent Guidelines

## Communication
- Reply to user in Traditional Chinese (繁體中文): terse, technical.
- Keep thinking, docs, comments, and commits in English to save tokens.

## Architecture & Scope
- `cmd/tokless/`: CLI entrypoint, arg parsing, daemon flags (`__proxy-watch`, `__proxy-run`), console hiding (`toklessw.exe` built with `-H windowsgui` on Windows).
- `internal/core/`: Central `AgentManifest` and `ToolManifest` registries (no per-agent/tool branching in command handlers).
- `internal/tools/`: Active tools (`rtk`, `headroom`, `codegraph`, `context-mode`, `principles`, `caveman`, `ponytail`). Note: `projectmem` is excluded.
  - `principles`, `caveman`, `ponytail`: Low-interference `InstructionOnly` blocks (no unrequested tests/Python mock scripts, output-only prose compression, minimal-diff reuse).
  - `codegraph`: Auto-initializes missing indexes and runs incremental `codegraph sync --quiet` when `pendingChanges` or `filesNeedingReindex` exist on healthy indexes.
- `internal/agents/`: Per-harness wiring, MCP adapters, shims, and BYOK routing across 16 agents (Claude, Codex, Antigravity, Copilot, Cursor, OpenCode, Cline, Droid, Grok, Kilo, Kimi, Pi, OMP, Amp, ZCode, DeepSeek).
  - Antigravity CLI on Windows never renames `agy.exe` (no `agy.cmd` shim; routes via `HKCU\Environment`, `~/.gemini/.env`, `Antigravity IDE\User\settings.json`); `installAntigravityShim()` auto-cleans legacy `agy.cmd` + `agy.real.exe` + `antigravity-cli-proxy.json`. POSIX keeps the fail-open `agy` shim.
  - Copilot VS Code proxy failure (e.g. missing `copilot-auth login`) degrades gracefully on default/multi-agent `proxy up`, `init`, `update`: reverts VS Code settings + warns, never rolls back 8787 or other agents.
- `internal/headroom/`: Local proxy lifecycle (port 8787), BYOK gateway (port 18787), supervisor/watchdog, OS autostart (`schtasks` / `launchd` / `systemd`), `HEADROOM_OPENAI_WS_PROPAGATE_UPSTREAM_CLOSE=1` default for Codex WebSockets, and 10 idempotent Headroom / Cloud Code / Antigravity runtime patches (`cloudcode_patch.go`) supporting `headroom-ai` 0.46.x and 0.47.x anchors (version-specific `old*/old*047` variants; `CloudCodePatchReport()` checks markers incl. `_fr_correlated_v4`, `_cc_tools_cache_v1`). `functionResponse` compaction must never mutate frozen-prefix turns (prompt-cache safety).
  - Proxy runtime record (`proxy.runtime.json`) stores `tokless_version`; `RestartOutdatedProxy()` runs on `tokless update` and `proxyStackHealthy()` treats an older-version 8787 as unhealthy (triggers `__proxy-ensure`). BYOK gateway mirrors this via `RestartOutdatedBYOKGateway()`.
  - Headroom child env defaults `OPENBLAS_NUM_THREADS=1`, `OMP_NUM_THREADS=1` unless user-set.
- `internal/commands/`: CLI commands (`init`, `doctor`, `update`, `disable`, `index`, `proxy`, `run-mcp`, `selfupdate`, `rtk-hook`).
  - `run-mcp`: Bounded MCP proxy for `context-mode` (exposes 4 core tools: `ctx_execute`, `ctx_batch`, `ctx_index`, `ctx_search`) and background CodeGraph/Headroom bootstrap.
  - `rtk_hook.go`: Distinguishes `||` from `|`, and unwraps single-command Windows `pwsh`/`powershell -Command` and `cmd /c` wrappers for RTK output compression. `rtk rewrite` runs with a 5s `exec.CommandContext` timeout + `WaitDelay` (fail-open). Antigravity hook skips rewriting read-only prompt-free commands (`kimiMayApprove`) when `rtk` is not on `PATH`, to avoid extra approval prompts from absolute-path wrappers.
  - `doctor_stats.go`: Queries Headroom savings/perf, RTK gain, CodeGraph status, and Context-Mode v2 `~/.context-mode/projects/*/context.db` (`node:sqlite` read-only stats).
  - `selfupdate.go`: Atomic binary swap + Windows companion `toklessw.exe` sync.
- `internal/util/`: Config mutation (idempotent byte-stable JSONC/TOML preserving comments), process execution, path resolution, unified instruction blocks. `util.Run` sets `cmd.WaitDelay = 1s` for captured/quiet/ctx commands (Windows grandchild pipe-hang guard).

## Host Isolation (Critical)
- **No proxy disruption**: Never stop, restart, or kill the active proxy on port 8787 (`tokless proxy down`).
- **No host mutation**: Never modify host installation directories (`%LOCALAPPDATA%\tokless`, `%LOCALAPPDATA%\Programs\tokless`, `%APPDATA%\uv\tools`, `%APPDATA%\npm`), Windows Registry (`HKCU\Environment`), or live user harness configs (`~/.codex`, `~/.gemini`, `%APPDATA%\Antigravity IDE`, etc.).
- **Test isolation**: Always use `t.TempDir()`, `util.SetHomeOverride()`, and `TOKLESS_TEST=1` (with `util.IsRunningInTest()` / `util.HasHomeOverride()` guards) when testing config mutations, runtime patches, or OS services/tasks.

## Config & Platform Rules
- **Idempotency**: Config writes must be byte-stable, preserve user key ordering, and retain JSONC/TOML comments via `internal/util` helpers.
- **Windows compatibility**:
  - `scripts/install.ps1` must remain strictly ASCII-only (PowerShell 5.1 safe): HTTPS-only redirect tag validation, TLS 1.2 (+1.3 when available) on PS 5.1, `.old` swap with rollback for both `tokless.exe` and `toklessw.exe`.
  - Background spawns must set `CREATE_NO_WINDOW` (`0x08000000`) / `HideWindow: true`.
  - Task Scheduler (`schtasks`) output parsing must remain locale-independent (handle localized Windows labels and CP950/UTF-8 decoding).
  - Use single-line commands in shell tool calls so the host RTK `PreToolUse` hook does not fail on multiline PowerShell here-strings.
  - Windows tests: drain `os.Pipe()` readers concurrently (~4 KB buffer deadlocks); self-update renames running exe to `<exe>.old` (ownership checks must accept it).

## Workflow & Git
- Build & Vet: `go build ./...` && `go vet ./...`
- Release: `& "C:\Program Files\Git\bin\bash.exe" scripts/build-release.sh <tag>` (builds all 6 binaries including `toklessw-windows-x64.exe` and `SHA256SUMS`). Or push signed `vX.Y.Z` tag → `.github/workflows/release.yml`; verify with `gh release view <tag> --repo wuc656/tokless`.
- Test: `go test ./...`
- CI (`ci.yml`): `ubuntu-latest` / `windows-latest` / `macos-15`, `timeout-minutes: 20`; macOS hosted runners often queue-time out (cancelled, not a test failure).
- Git: All commits and tags must be signed (`git commit -S`, `git tag -s`) using the environment's configured signing method.
- `gh` defaults to upstream; always pass `--repo wuc656/tokless`.
- Upstream sync: `upstream` = `HoangP8/tokless`; merge (not rebase) and keep fork customizations (`wuc656/tokless` URLs, `toklessw.exe`, Cloud Code patches, `projectmem` excluded).
- Never commit `scripts/__pycache__/`.
