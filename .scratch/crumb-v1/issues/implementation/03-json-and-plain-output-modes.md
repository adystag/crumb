# 03: Structured --json and --plain output modes

**What to build:** Machine-readable output modes for `crumb` so audit results can be consumed by scripts, `jq`, `xargs`, `fzf`, or `wc -l`: `--json` emits a structured JSON array of Entries, `--plain` emits one path or ID per line, and conflicting output flags fail fast.

**Blocked by:** 01 (Concurrent $PATH discovery and ls -l output)

**Status:** ready-for-agent

- [ ] `crumb --json` writes a valid JSON array to stdout (`[]` when no Entries match, never `null`).
- [ ] Each JSON Entry includes `source`, `id`, `name`, `exempt` (`bool`), and optional `path`, `mode`, `owner`, `group`, `size` (exact integer bytes), `mod_time` (RFC 3339), `symlink_target`, and `metadata` (with `omitempty` on optional fields).
- [ ] `crumb --plain` writes one Entry per line to stdout: `path` when present, otherwise `id`, with no extra formatting or columns.
- [ ] Passing both `--json` and `--plain` together fails fast with a clear usage error on stderr and exit `1`.
- [ ] All notices, warnings, and errors remain strictly on stderr so `--json` and `--plain` stdout output stays cleanly parseable.
- [ ] `go test -race ./...` passes with unit and CLI integration tests covering empty and populated `--json` output, symlink/non-filesystem fields, `--plain` output, and `--json` + `--plain` rejection.
