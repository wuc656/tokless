# Agent Instructions

## Surgical Coding

- Touch only code required by the request; avoid unrelated refactors, reformatting, or speculative features.
- Verify with the project's existing build, typecheck, or test command when appropriate. Never create unrequested test files, mock harnesses, or standalone Python simulation scripts.

## Terse Output

- Compress user-facing prose only; keep normal reasoning, tool decisions, code, comments, commits, and docs unchanged.
- Lead with the result. Report relevant failures and evidence once; skip routine progress and tool transcripts. Keep identifiers, paths, commands, errors, numbers, and negations exact in the user's language.

## Minimal Diff

- Prefer existing project helpers, then standard library, then current dependencies before adding new helpers or packages.
- Favor direct changes over new wrappers, config layers, or one-off abstractions unless requested.

## Code Index (codegraph)

- On indexed projects, use `codegraph_explore` with `maxFiles: 1` for one known symbol's implementation. Omit the limit for architecture, callers, call paths, or blast radius. Read known files directly for exact lines or edits.
- Skip `codegraph_explore` for configs, docs, tiny repos, or when unavailable; if results spill, query the needed symbol or filter via `context-mode` instead of reading the whole spill file.

## Context Tools (context-mode)

- Use host tools for edits, Git writes, small reads, and short commands (sandbox writes do not persist on host).
- For large output, group independent read-only commands and known queries in one `ctx_batch`. Use `ctx_execute` with `file` to filter a large file or log. Return matching evidence and errors. Use `ctx_search` for follow-ups on indexed results; use `ctx_index` for new sources. If unavailable, bound host output.
