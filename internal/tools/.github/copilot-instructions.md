# tokless:copilot-instructions begin
## Context Tools (context-mode)

- Use host tools for edits, Git writes, small reads, and short commands (sandbox writes do not persist on host).
- For large output, group independent read-only commands and known queries in one `ctx_batch`. Use `ctx_execute` with `file` to filter a large file or log. Return matching evidence and errors. Use `ctx_search` for follow-ups on indexed results; use `ctx_index` for new sources. If unavailable, bound host output.
# tokless:copilot-instructions end








