# Design the extensible Source contract and runtime plugin model

Type: grilling
Status: resolved
Blocked by: 04

## Question

Building on [Define the Source domain model and item identity](./04-source-domain-model-and-item-identity.md), how should the internal Go `Source` contract and the runtime user-extension mechanism (Option C) be designed?

Decisions to resolve:
- **Internal Go `Source` interface**: What methods, context/cancellation semantics, and metadata does a built-in Source expose?
- **Runtime plugin discovery & registration**: How do users add custom Sources without recompiling `crumb`—declarative commands in config, executable plugins on `$PATH` / plugin directory (e.g., `crumb-source-<name>`), or both?
- **Plugin wire protocol**: What stdout format should external Sources emit (e.g., JSON array, JSON Lines, plain tab/newline lines), what fields are required vs optional, and how is protocol versioning handled?
- **Execution guardrails**: Per-plugin timeouts, environment variable passing, stderr diagnostics, and behavior when a built-in optional tool (like `nvm` or `flatpak`) is not installed on the machine.
- **Enable/disable controls**: Can users disable built-in Sources (e.g., turn off `flatpak` or `nvm`) in config or via CLI flags?

## Answer

Recorded in [ADR-0002: Runtime Source Plugin Protocol](../../../docs/adr/0002-runtime-source-plugin-protocol.md).

### Internal Go Source Contract
- **Core `Source` interface** (small, idiomatic Go):
  ```go
  type Source interface {
      Name() string
      Discover(ctx context.Context) ([]Entry, error)
  }
  ```
- **Optional `PathOwner` interface** (`OwnedPaths() []string`): Implemented internally by built-in Sources (`nvm`, `flatpak`) so `$PATH` skips their owned directories up front. Not exposed as a user plugin config knob in v1 (canonical-path deduplication per ADR-0001 already handles overlap for custom plugins).
- **Sentinel `ErrUnavailable`**: Distinguishes an absent optional ecosystem (e.g., `flatpak` binary not on `$PATH`, `$NVM_DIR` not found) from real discovery failures. Absent built-in Sources quietly yield zero Entries with no error or recurring stderr warning.

### Runtime Plugin Registration & Naming
- **Explicit config declaration only**: Users register custom Sources in the config file with `name`, `command` (`[]string` argv array), and optional `timeout` / `enabled`. No auto-discovery of `crumb-source-*` executables in v1.
- **Enable/disable & name validation**: All built-in Sources (`path`, `nvm`, `flatpak`) are enabled by default and individually toggleable in config (plus CLI Source filtering). Config validation fails fast if a custom Source reuses a reserved built-in name (`path`, `nvm`, `flatpak`) or duplicates another custom Source name.

### Runtime Wire Protocol (NDJSON)
- **Format**: JSON Lines (NDJSON) on stdout—one JSON object per line; blank lines are ignored.
- **Schema per line**:
  - `path` (optional `string`): When provided, `id` defaults to its canonical path, `name` defaults to `filepath.Base(path)`, and Crumb automatically populates `ls -l` stats via `lstat`.
  - `id` (`string`) and `name` (`string`): Required when `path` is omitted; may be explicitly supplied even when `path` is present.
  - `size` (optional `int64`): For non-filesystem plugins to populate `ls -l` size.
  - `metadata` (optional `map[string]string`): Source-specific metadata.
- **Ownership & parsing rules**:
  - Crumb always stamps `entry.Source` with the configured Source name (plugins cannot spoof another Source).
  - Malformed JSON or an object missing both `path` and (`id` + `name`) fails the Source with a line-numbered error.
  - Duplicate `id`s emitted by the same plugin are deduplicated silently, keeping first seen.

### Subprocess Execution & Guardrails
- **Invocation**: Direct `exec.CommandContext` with the explicit `command` argv array (expanding leading `~/` on `command[0]`; never implicitly wrapping in `sh -c`).
- **Timeouts & cleanup**: Default **10-second** timeout for subprocess Sources (`flatpak` and custom plugins), overridable per custom Source in config. Subprocesses run in their own Linux process group (`Setpgid: true`) so timeout or cancellation kills the full process tree (`-pgid`).
- **Environment & stderr**: Inherits current process environment plus `CRUMB_PROTOCOL_VERSION=1` and `CRUMB_SOURCE_NAME=<name>`. Stderr is captured (never leaking into Crumb's stdout) and surfaced on error or verbose diagnostics.
- **Exit codes**: Exit `0` = success (empty stdout = zero Entries, which is also how a dotfiles plugin opts out when a tool is absent). Missing configured executable or non-zero exit = loud Source error reporting exit status and captured stderr.
