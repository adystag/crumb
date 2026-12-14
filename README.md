<p align="center">
  <img src="docs/assets/crumb-icon.png" alt="Crumb icon" width="160">
</p>

<h1 align="center">Crumb</h1>

<p align="center">A small record of what you install.</p>

<p align="center">
  <a href="https://github.com/adystag/crumb">
    <img src="https://img.shields.io/badge/vibe_coded-yes-ff69b4?style=flat-square" alt="vibe coded">
  </a>
</p>

<p align="center">
  <a href="#why">Why</a> · <a href="#install">Install</a> · <a href="#quick-start">Quick start</a> · <a href="#what-it-scans">What it scans</a> · <a href="#commands">Commands</a> · <a href="#configuration">Configuration</a> · <a href="#plugins">Plugins</a> · <a href="#how-it-works">How it works</a> · <a href="#limits">Limits</a> · <a href="#development">Development</a> · <a href="#license">License</a>
</p>

## Why

I install things and forget them: a CLI for one project, a language runtime I meant to try, an app I opened twice. They're small individually, but after a year or two they add up. I can't tell anymore what I actually use from what I merely installed.

Crumb is built to help me remember what I installed. I run it once to record what's already on the machine, then later to see what's been added since. It doesn't install, remove, or clean anything; it just keeps the difference in one place, so I can see what changed before deciding what stays.

## Install

Crumb is a Linux CLI and builds with Go 1.27.4 or newer, matching `go.mod`. There are no prebuilt binaries or distro packages yet.

**With `go install`** — once the module is published and tagged:

```sh
go install github.com/adystag/crumb/cmd/crumb@latest
```

Go puts the binary in `$(go env GOBIN)`, or `$(go env GOPATH)/bin` when `GOBIN` is unset. Add that directory to `PATH` if needed:

```sh
export PATH="$(go env GOPATH)/bin:$PATH"
```

**From a clone** — works today:

```sh
git clone https://github.com/adystag/crumb.git
cd crumb
go install ./cmd/crumb
```

Or build straight into a directory already on `PATH`:

```sh
go build -o "$HOME/.local/bin/crumb" ./cmd/crumb
```

Check it:

```sh
crumb version
```

## Quick start

Run `crumb init` once, when the machine is in a state you're happy with:

```sh
crumb init
```

Later, `crumb` lists what has appeared since that snapshot:

```sh
crumb
```

```text
-rwxr-xr-x  adystag adystag  4.2M Dec 11 10:15  [path]     /usr/local/bin/rg
lrwxrwxrwx  adystag adystag    38 Dec 10 08:40  [path]     /home/adystag/.local/bin/fd -> /opt/fd/bin/fd
drwxr-xr-x  adystag adystag  4.0K Dec 09 14:22  [nvm]      /home/adystag/.nvm/versions/node/v22.14.0
----------  -       -       248M  -             [flatpak]  org.mozilla.firefox (user, stable)
```

`crumb status` shows the baseline's path, creation time, and per-source counts. `--json` emits structured output; `--plain` prints one path or ID per line.

Keep the baseline up to date with `crumb init --force` when you want the current state to become the new reference.

## What it scans

- **path** — executables on `$PATH` (snapshotted in the baseline; `$NVM_DIR` is exempt by default when `nvm` is enabled so active Node binaries stay visible).
- **nvm** — every installed Node version directory under `$NVM_DIR/versions/node`, active or not (reported live, not snapshotted).
- **flatpak** — installed applications via `flatpak list --app` (reported live, not snapshotted).
- **plugins** — any command you configure to emit entries (snapshotted in the baseline unless listed in `exempt_sources`).

Entries are compared by `(source, id)`, not just by path. Specialized built-in sources (`nvm`, `flatpak`) are always listed live rather than recorded in the baseline, while `$PATH` skips Flatpak `exports/bin` and plugins win over `$PATH` when they discover the same canonical file.

## Commands

| Command | What it does |
|---|---|
| `crumb` | List entries added since the baseline |
| `crumb init` | Record the current machine as the baseline |
| `crumb status` | Show baseline metadata and per-source counts |
| `crumb sources` | List configured sources |
| `crumb version` | Print the version |

Useful flags: `--all` to ignore the baseline, `--source <name>` to restrict a run, `--exempt-path` for one-off path exemptions, `--json` and `--plain` for machine-readable output, `-j` to set concurrency.

Exit codes: `0` success, `1` error, `2` partial source failure, `130`/`143` interrupted.

## Configuration

Crumb reads JSONC from `--config`, then `CRUMB_CONFIG`, then `$XDG_CONFIG_HOME/crumb/config.jsonc`, then `~/.config/crumb/config.jsonc`. A missing config file means defaults.

```jsonc
{
  "concurrency": 8,

  // Always list entries under these paths, even if baselined.
  "exempt_paths": ["~/.local/bin"],

  // Show all entries from a baselined source (such as path or a plugin) even when baselined.
  "exempt_sources": ["cargo"],

  "sources": {
    "path": { "enabled": true },
    "nvm": { "enabled": true },
    "flatpak": { "enabled": true }
  },

  "plugins": [
    {
      "name": "cargo",
      "command": ["~/.config/crumb/plugins/cargo.sh"],
      "timeout": "10s"
    }
  ]
}
```

Exempt paths and exempt sources are always listed even when present in the baseline. Built-in `nvm` and `flatpak` are reported live by default and are not snapshotted during `init`.

## Plugins

A plugin is a command that prints one JSON object per line. `path` is enough; Crumb fills in `id`, `name`, and file metadata:

```sh
#!/bin/sh
command -v cargo >/dev/null || exit 0
find "$HOME/.cargo/bin" -maxdepth 1 -type f -perm /111 |
  while read -r p; do printf '{"path": "%s"}\n' "$p"; done
```

Declare it under `plugins` as shown above. Crumb runs the command directly, sets `CRUMB_PROTOCOL_VERSION=1` and `CRUMB_SOURCE_NAME`, and kills the process group on timeout. Default timeout is 10s; stdout is capped at 32 MiB.

## How it works

- The baseline lives at `~/.local/state/crumb/baseline.json` (or `--baseline`/`CRUMB_BASELINE`) and is written atomically via a temp file and rename.
- Entries store only stable identity fields (`source`, `id`, `name`, `path`). Permissions, size, and mtime are read fresh each run.
- `$PATH` identity is the canonical parent directory plus binary name, so `/usr/bin/python3` and `/usr/local/bin/python3` stay distinct while `/bin` and `/usr/bin` aliases collapse.
- Sources run concurrently; directories within a source run concurrently; files within a directory are scanned sequentially. Workers default to `min(GOMAXPROCS, 16)` capped by `RLIMIT_NOFILE / 8`.
- Subprocess sources get process-group cleanup, a 10s default timeout, 32 MiB of stdout, 1 MiB per line, and 64 KiB of stderr.

## Limits

- Linux only.
- Additions only: uninstalls and replacements are not reported.
- The snapshot is manual; re-run `crumb init --force` to reset the reference.
- No glob patterns in path rules.
- No direct `dpkg`, `rpm`, or `pacman` database parsing.
- Flatpak identity intentionally ignores version, so app updates are not drift.

## Development

```sh
gofmt -l .
go vet ./...
go test -race ./...
```

Built with AI assistance: I set the direction, reviewed the changes, and ran the tests; much of the implementation was written by an AI coding agent.

Design notes: [GLOSSARY.md](GLOSSARY.md) and [docs/adr](docs/adr).

## License

MIT © 2026 adystag
