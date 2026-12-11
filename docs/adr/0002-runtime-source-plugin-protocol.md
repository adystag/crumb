# Runtime Source Plugin Protocol

Status: accepted

Crumb extends beyond its built-in Go Sources (`path`, `nvm`, `flatpak`) via explicitly configured external commands declared in the config file and communicating over JSON Lines (NDJSON) on stdout. Each plugin executes directly as an `argv` array in its own Linux process group (no implicit `sh -c`) under a configurable per-Source timeout (default 10s), receives `CRUMB_PROTOCOL_VERSION=1` and `CRUMB_SOURCE_NAME`, and emits one JSON Entry object per line (`path` alone suffices to default `id` and `name` and trigger automatic `lstat` enrichment; Crumb always stamps `source` itself). Exit `0` with empty stdout represents zero Entries, while non-zero exits, missing executables, or malformed NDJSON surface as Source errors.

## Considered Options

- **Auto-discovered executables on `$PATH` or `~/.config/crumb/plugins/` (`crumb-source-*`)**: Rejected for v1 to avoid implicit execution of forgotten or untrusted binaries and naming collisions; can be layered on later without breaking explicit config.
- **Go `plugin` package or gRPC/IPC server**: Rejected because Go plugins require matching toolchain versions/CGO and RPC protocols are heavy for 5-line shell or Python ecosystem scripts.
- **Single JSON array or plain TSV on stdout**: Rejected because NDJSON is both streaming-friendly and painless to generate from shell scripts (`jq`, loops) while supporting structured `metadata` without delimiter escaping bugs.

## Consequences

- Writing a custom Source (e.g., `cargo`, `pyenv`, `snap`, `mise`) requires no Go toolchain or recompilation—a small shell script printing `{"path": "..."}` lines is sufficient.
- Process-group termination (`Setpgid: true`) ensures timed-out wrapper scripts (`sh -c ...`) do not leak orphan child processes.
- Changes to required NDJSON fields or semantics must bump `CRUMB_PROTOCOL_VERSION`.
