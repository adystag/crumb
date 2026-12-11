# Discovery Mechanisms for `nvm` and `flatpak` on Linux

Primary-source findings to inform the design of Crumb's built-in `nvm` and `flatpak` Sources and item identity model.

---

## 1. `nvm` on Linux

### 1.1 Locating the `nvm` Root Directory

`nvm` resolves its installation root (`$NVM_DIR`) in the following order according to the official installer and runtime script:

1. **Explicit `$NVM_DIR` environment variable**: If `$NVM_DIR` is set and non-empty, `nvm` uses it directly (stripping trailing slashes with a warning in `nvm.sh`). ([`nvm-sh/nvm` `install.sh` — `nvm_install_dir`](https://github.com/nvm-sh/nvm/blob/master/install.sh), [`nvm.sh` L922–967](https://github.com/nvm-sh/nvm/blob/master/nvm.sh#L922-L967))
2. **Default install location (XDG vs legacy)**: When `$NVM_DIR` is not explicitly set:
   - If `$XDG_CONFIG_HOME` is **set and non-empty**, `nvm` defaults to **`$XDG_CONFIG_HOME/nvm`** (typically `~/.config/nvm` when `XDG_CONFIG_HOME="$HOME/.config"`).
   - If `$XDG_CONFIG_HOME` is **unset or empty**, `nvm` defaults to **`$HOME/.nvm`** (it does *not* default to `~/.config/nvm` when `XDG_CONFIG_HOME` is unset).
   - Specifically, the profile snippet written by `install.sh` is:
     ```sh
     export NVM_DIR="$([ -z "${XDG_CONFIG_HOME-}" ] && printf %s "${HOME}/.nvm" || printf %s "${XDG_CONFIG_HOME}/nvm")"
     [ -s "$NVM_DIR/nvm.sh" ] && \. "$NVM_DIR/nvm.sh"
     ```
     ([`nvm-sh/nvm` `install.sh` — `nvm_default_install_dir`](https://github.com/nvm-sh/nvm/blob/master/install.sh), [`README.md` — Installing and Updating](https://github.com/nvm-sh/nvm/blob/master/README.md#installing-and-updating))
3. **Runtime script-source auto-detection**: When `nvm.sh` is sourced without `$NVM_DIR` set, `bash`, `zsh`, and `ksh93` infer `NVM_DIR` from the directory containing `nvm.sh` itself; other shells (e.g., `dash`) fall back to the `$XDG_CONFIG_HOME/nvm` or `$HOME/.nvm` rule above. ([`nvm.sh` L922–956](https://github.com/nvm-sh/nvm/blob/master/nvm.sh#L922-L956), [`README.md` — Environment variables](https://github.com/nvm-sh/nvm/blob/master/README.md#environment-variables))

> **Implication for Crumb:** Resolve `$NVM_DIR` first if set; otherwise check `$XDG_CONFIG_HOME/nvm` (when `$XDG_CONFIG_HOME` is non-empty), `$HOME/.config/nvm` (defensive fallback if a user installed under XDG in a different shell session), and `$HOME/.nvm`.

### 1.2 Storage Layout for Installed Node Versions and Binaries

`nvm` stores each installed runtime version in its own isolated prefix directory, defined by `nvm_version_dir()` and `nvm_version_path()` in `nvm.sh` ([`nvm.sh` L1328–1366](https://github.com/nvm-sh/nvm/blob/master/nvm.sh#L1328-L1366)):

| Runtime / Era | Version Prefix Directory | Binaries Directory | Global Modules Directory |
|---|---|---|---|
| **Node.js `>= v0.12.0`** (standard modern layout) | `$NVM_DIR/versions/node/<version>` (e.g., `v22.14.0`) | `$NVM_DIR/versions/node/<version>/bin` | `$NVM_DIR/versions/node/<version>/lib/node_modules` |
| **Node.js `< v0.12.0`** (legacy) | `$NVM_DIR/<version>` | `$NVM_DIR/<version>/bin` | `$NVM_DIR/<version>/lib/node_modules` |
| **io.js** (legacy) | `$NVM_DIR/versions/io.js/<version>` | `$NVM_DIR/versions/io.js/<version>/bin` | `$NVM_DIR/versions/io.js/<version>/lib/node_modules` |

Additional layout notes:
- **Per-version isolation**: Global npm packages installed under one Node version live exclusively under that version's prefix (`lib/node_modules` and `bin`) and are **not** shared across other installed versions—which is why `nvm` offers `--reinstall-packages-from`, `nvm reinstall-packages`, and `$NVM_DIR/default-packages`. ([`README.md` — Migrating Global Packages](https://github.com/nvm-sh/nvm/blob/master/README.md#migrating-global-packages-while-installing), [`README.md` — Important Notes](https://github.com/nvm-sh/nvm/blob/master/README.md#important-notes))
- **Optional `current` symlink**: Only created if the user explicitly sets `NVM_SYMLINK_CURRENT=true`, in which case `nvm use` maintains `$NVM_DIR/current -> <active version dir>`. It must not be assumed to exist. ([`nvm.sh` L4799–4801](https://github.com/nvm-sh/nvm/blob/master/nvm.sh#L4799-L4801))
- **Aliases**: Named aliases (such as `default` and `lts/*`) are stored under `$NVM_DIR/alias/`.

### 1.3 Bundled Node Binaries vs. Globally Installed npm Packages

Every installed Node.js version directory serves as npm's Unix `{prefix}` (npm defaults `{prefix}` to one level above `bin/node`, i.e., `$NVM_DIR/versions/node/<version>`). ([`npm/cli` `folders.md`](https://docs.npmjs.com/cli/v11/configuring-npm/folders))

#### Bundled executables installed by Node.js itself
According to Node.js's official installer script ([`nodejs/node` `tools/install.py` L112–125, L206–210](https://github.com/nodejs/node/blob/main/tools/install.py#L112-L125)):

- **`bin/node`**: Regular compiled ELF binary.
- **`bin/npm`**: Symlink to `../lib/node_modules/npm/bin/npm-cli.js`.
- **`bin/npx`**: Symlink to `../lib/node_modules/npm/bin/npx-cli.js`.
- **`bin/corepack`**: Symlink to `../lib/node_modules/corepack/dist/corepack.js`.
  - Bundled starting in Node.js `v14.19.0` / `v16.9.0` and **removed from Node.js distributions starting with Node.js `v25.0.0`** ([`nodejs/node` v22.x `doc/api/corepack.md`](https://github.com/nodejs/node/blob/v22.x/doc/api/corepack.md), [`nodejs/node` `CHANGELOG_V25.md`](https://github.com/nodejs/node/blob/main/doc/changelogs/CHANGELOG_V25.md) PRs #57617 and #59835).
  - Running `corepack enable` additionally installs package-manager shims (`yarn`, `yarnpkg`, `pnpm`, `pnpx`) into the same `bin/` directory.

#### Globally installed packages (`npm install -g` / `npm link`)
According to the official npm folders specification ([`npm/cli` `folders.md`](https://docs.npmjs.com/cli/v11/configuring-npm/folders)):

- Unscoped packages are unpacked into `{prefix}/lib/node_modules/<pkg>`.
- Scoped packages are unpacked into `{prefix}/lib/node_modules/@<scope>/<pkg>`.
- Any executables declared in the package's `package.json` `bin` field are **symlinked into `{prefix}/bin/<cmd>`** (pointing into `../lib/node_modules/<pkg>/...` or `../lib/node_modules/@<scope>/<pkg>/...`).
- `npm link` creates a symlink at `{prefix}/lib/node_modules/<pkg>` pointing to a local working tree and symlinks its `bin` entries into `{prefix}/bin/<cmd>`.

> **Critical design nuance for Crumb:** Checking only whether a file in `bin/` is a symlink into `../lib/node_modules/...` does **not** separate bundled tools from user-installed global packages, because **`npm`, `npx`, and `corepack` are also symlinks into `../lib/node_modules/`** (`../lib/node_modules/npm/...` and `../lib/node_modules/corepack/...`). Distinguishing bundled tools from user-installed globals requires checking the binary name or resolved package name (`node`, `npm`, `npx`, `corepack`), or additionally inspecting `lib/node_modules/`.

### 1.4 Interaction with `$PATH`

- When `nvm.sh` is sourced without `--no-use`, `nvm_auto use` resolves the `default` alias (or `.nvmrc` if no `default` alias is set) and calls `nvm use`. ([`nvm.sh` L7819–7878, L7912–7923](https://github.com/nvm-sh/nvm/blob/master/nvm.sh#L7819-L7878))
- `nvm use` invokes `nvm_change_path "${PATH}" "/bin" "${NVM_VERSION_DIR}"`, which prepends (or replaces an existing nvm entry in) `$PATH` with **only the single active version's `bin/` directory** (`$NVM_DIR/versions/node/<active-version>/bin`), and exports `NVM_BIN="${NVM_VERSION_DIR}/bin"` and `NVM_INC`. ([`nvm.sh` L1837–1870](https://github.com/nvm-sh/nvm/blob/master/nvm.sh#L1837-L1870), [`nvm.sh` L4783–4798](https://github.com/nvm-sh/nvm/blob/master/nvm.sh#L4783-L4798), [`README.md` — Environment variables](https://github.com/nvm-sh/nvm/blob/master/README.md#environment-variables))
- `nvm deactivate` strips `$NVM_DIR/*/bin` from `$PATH` and unsets `NVM_BIN` and `NVM_INC`. ([`nvm.sh` L6654–6707](https://github.com/nvm-sh/nvm/blob/master/nvm.sh#L6654-L6707))

> **Implications for Crumb:**
> 1. **Inactive versions are never on `$PATH`**: A `$PATH`-only scanner cannot see global CLIs or runtimes installed under inactive `nvm` versions (nor any version at all when `nvm.sh` was sourced with `--no-use` or not sourced in a non-interactive environment).
> 2. **Overlap with `$PATH` for the active version**: In an interactive shell where `nvm` has activated a version, `$NVM_DIR/versions/node/<active>/bin` **is** on `$PATH`, so both Crumb's `$PATH` Source and `nvm` Source would see the active version's binaries unless Crumb scopes items by Source or deduplicates/excludes `$NVM_DIR` from `$PATH` discovery.

### 1.5 Shell Function vs. Executable Binary

- **`nvm` has no executable binary in `$PATH`.** The official README explicitly states:
  > *"Please note that `which nvm` will not work, since `nvm` is a sourced shell function, not an executable binary."* ([`nvm-sh/nvm` `README.md` — Verify Installation](https://github.com/nvm-sh/nvm/blob/master/README.md#verify-installation))
- Because `nvm` must mutate the caller's `$PATH` in place, it is strictly a POSIX-compliant shell function defined when sourcing `$NVM_DIR/nvm.sh`.
- The repository does ship a helper bash script `$NVM_DIR/nvm-exec` ([`nvm-sh/nvm` `nvm-exec`](https://github.com/nvm-sh/nvm/blob/master/nvm-exec)), which sources `nvm.sh --no-use`, runs `nvm use`, and `exec`s a command; however, `install.sh` does not add `$NVM_DIR` to `$PATH`, and `nvm-exec` is for running commands under a Node version, not querying `nvm`.

> **Implication for Crumb:** Crumb **cannot** invoke `nvm` via `exec.Command("nvm", ...)`. Discovering `nvm` directly from the filesystem (`$NVM_DIR/versions/node/<version>/bin`) avoids fragile and slow subshell sourcing of `nvm.sh` and works identically in interactive and non-interactive contexts.

---

## 2. `flatpak` on Linux

### 2.1 Authoritative CLI and Filesystem Discovery

#### Authoritative CLI: `flatpak list`
The primary, supported discovery interface is `flatpak list` ([`flatpak-list(1)` — `doc/flatpak-list.xml`](https://github.com/flatpak/flatpak/blob/main/doc/flatpak-list.xml), [Flatpak Command Reference](https://docs.flatpak.org/en/latest/flatpak-command-reference.html)):

- **Filtering apps vs. runtimes/extensions**:
  - Default (no `--app` or `--runtime`): lists both applications and runtimes (hiding `.Locale`/`.Debug` sub-refs unless `-a`/`--all` is passed). ([`app/flatpak-builtins-list.c` L216–232](https://github.com/flatpak/flatpak/blob/main/app/flatpak-builtins-list.c#L216-L232))
  - **`--app`**: lists installed **applications only** (excludes runtimes and runtime extensions).
  - **`--runtime`**: lists installed runtimes/extensions only.
- **Installation scopes**:
  - Default (no scope flag): lists **all** installations combined—per-user (`--user`), default system-wide (`--system`), and any extra system-wide installations configured in `/etc/flatpak/installations.d/*.conf`.
  - **`--user`** (`-u`): per-user installation only.
  - **`--system`**: default system-wide installation only (equivalent to `--installation=default`).
  - **`--installation=NAME`**: specific custom system-wide installation from `/etc/flatpak/installations.d/`.
- **Selecting structured columns (`--columns=FIELD,...`)**:
  - Supported fields ([`doc/flatpak-list.xml`](https://github.com/flatpak/flatpak/blob/main/doc/flatpak-list.xml), [`app/flatpak-builtins-list.c` L60–76](https://github.com/flatpak/flatpak/blob/main/app/flatpak-builtins-list.c#L60-L76)):
    `name`, `description`, `application` (application/runtime ID), `version`, `branch`, `arch`, `runtime`, `origin`, `installation`, `ref` (partial ref `<id>/<arch>/<branch>`), `active` (commit), `latest` (commit), `size`, `options`, `all`, `help`.
  - **`installation` column values** ([`common/flatpak-dir.c` L3635–3647](https://github.com/flatpak/flatpak/blob/main/common/flatpak-dir.c#L3635-L3647)): `"user"`, `"system"`, or `"system (<id>)"` for named extra installations.
- **Machine-parseable output when stdout is not a TTY (e.g., `os/exec` pipe)**:
  - `flatpak_fancy_output()` returns `FALSE` whenever `!isatty(STDOUT_FILENO)` (or `FLATPAK_FANCY_OUTPUT=0` or `G_MESSAGES_DEBUG` is set). ([`app/flatpak-tty-utils.c` L45–70](https://github.com/flatpak/flatpak/blob/main/app/flatpak-tty-utils.c#L45-L70))
  - When `flatpak_fancy_output()` is `FALSE`, `FlatpakTablePrinter` **suppresses the header row**, **does not pad or ellipsize cells**, and prints **tab-separated (`\t`) values**, one row per line. ([`app/flatpak-table-printer.c` L622, L704–724](https://github.com/flatpak/flatpak/blob/main/app/flatpak-table-printer.c#L704-L724))
  - Example portable invocation:
    ```sh
    flatpak list --app --columns=application,arch,branch,origin,installation
    ```
  - **Version note on `--json` (`-j`)**: JSON output was only added in Flatpak **1.17.0** ([`flatpak/flatpak` `NEWS`](https://github.com/flatpak/flatpak/blob/main/NEWS), PR #6337). Older LTS Linux distributions shipping Flatpak 1.14–1.16 do not recognize `--json`, making `--columns=...` TSV parsing the portable choice.

#### Underlying Filesystem Layout
Flatpak stores installation state in three possible places ([`flatpak(1)` — `doc/flatpak.xml`](https://github.com/flatpak/flatpak/blob/main/doc/flatpak.xml), [`flatpak-installation(5)` — `doc/flatpak-installation.xml`](https://github.com/flatpak/flatpak/blob/main/doc/flatpak-installation.xml)):

- **Default system-wide installation**: `/var/lib/flatpak/` (overridable at runtime via `$FLATPAK_SYSTEM_DIR` or at build time via `-Dsystem_install_dir`).
- **Per-user installation**: `$XDG_DATA_HOME/flatpak/` (defaulting to `$HOME/.local/share/flatpak/`, overridable via `$FLATPAK_USER_DIR`).
- **Extra system-wide installations**: INI files under `/etc/flatpak/installations.d/*.conf` with `[Installation "NAME"]` and mandatory `Path=...`.
- Inside each installation root:
  - `app/<app-id>/<arch>/<branch>/active` — symlink to the active deployed OSTree checkout for each installed application.
  - `runtime/<id>/<arch>/<branch>/active` — symlink for each installed runtime/extension.
  - `repo/` — local OSTree repository.
  - `exports/` — host-visible exported assets.

> **Why CLI beats raw filesystem traversal for Flatpak:** Invoking `flatpak list --app --columns=...` automatically honors `$FLATPAK_SYSTEM_DIR`, `$FLATPAK_USER_DIR`, `$XDG_DATA_HOME`, and `/etc/flatpak/installations.d/*.conf`, and decodes binary GVariant `deploy` metadata (`origin`, `version`, `name`) without Crumb reimplementing Flatpak's internal storage format.

### 2.2 Exported Binaries, `.desktop` Files, and `$PATH`

For every deployed **application** (runtimes never export anything), Flatpak populates `<installation>/exports/` ([`common/flatpak-dir.c` L9296–9330, L10445–10497](https://github.com/flatpak/flatpak/blob/main/common/flatpak-dir.c#L10445-L10497)):

- **Exported CLI wrapper scripts (`<installation>/exports/bin/<app-id>`)**:
  - Paths: `/var/lib/flatpak/exports/bin/<app-id>`, `~/.local/share/flatpak/exports/bin/<app-id>`, and `<custom-path>/exports/bin/<app-id>`.
  - Flatpak generates a `0755` POSIX shell wrapper named literally after the Application ID (e.g., `org.mozilla.firefox`) containing:
    ```sh
    #!/bin/sh
    exec /usr/bin/flatpak run --branch=<branch> --arch=<arch> <app-id> "$@"
    ```
    (using `$FLATPAK_BINARY` if set at deploy time, otherwise `FLATPAK_BINDIR/flatpak`), and symlinks it into `<installation>/exports/bin/`.
  - Because the filename is just `<app-id>`, only one "current" branch/arch per installation has a wrapper in `exports/bin/` even if multiple branches of the same app are installed.
- **Exported `.desktop` files and desktop assets (`<installation>/exports/share/...`)**:
  - `.desktop` files live in `<installation>/exports/share/applications/<app-id>.desktop` (rewritten to `Exec=/usr/bin/flatpak run ...`), alongside `share/icons`, `share/dbus-1/services`, `share/metainfo`, `share/mime/packages`, etc. ([Flatpak Conventions](https://docs.flatpak.org/en/latest/conventions.html), [`common/flatpak-dir.c` L9302–9311](https://github.com/flatpak/flatpak/blob/main/common/flatpak-dir.c#L9302-L9311))
- **Are `exports/bin` directories on `$PATH`?**
  - **No, not by default upstream.** All official Flatpak profile scripts—[`profile/flatpak.sh`](https://github.com/flatpak/flatpak/blob/main/profile/flatpak.sh), [`profile/flatpak.csh`](https://github.com/flatpak/flatpak/blob/main/profile/flatpak.csh), and [`profile/flatpak.fish`](https://github.com/flatpak/flatpak/blob/main/profile/flatpak.fish)—**only prepend `<installation>/exports/share` to `$XDG_DATA_DIRS`** (discovered via `$XDG_DATA_HOME/flatpak` and `flatpak --installations`). None of them modify `$PATH`.
  - Consequently, `exports/bin` is **not** on `$PATH` on standard Linux setups unless a user or distribution explicitly adds it.

> **Implications for Crumb:**
> 1. Crumb's `$PATH` Source will **not** discover Flatpak apps on typical Linux machines; a dedicated `flatpak` Source is essential.
> 2. If a user *has* manually added `exports/bin` to `$PATH`, Crumb's `$PATH` Source would also see the `<app-id>` wrapper scripts there (potential overlap with the `flatpak` Source).

### 2.3 Stable Identity Model and Behavior When `flatpak` Is Absent

#### Stable Identifier
- **Application ID**: A reverse-DNS identifier (e.g., `org.mozilla.firefox`, `org.gnome.Dictionary`) that uniquely identifies an application within a namespace. ([Flatpak Conventions — Application IDs](https://docs.flatpak.org/en/latest/conventions.html#application-ids))
- **Identifier triple / Ref**: Flatpak identifies every deployed object by the triple `<id>/<arch>/<branch>` (full OSTree ref: `app/<id>/<arch>/<branch>`, e.g., `app/org.mozilla.firefox/x86_64/stable`). ([Using Flatpak — Identifiers](https://docs.flatpak.org/en/latest/using-flatpak.html#identifiers), [Under the Hood](https://docs.flatpak.org/en/latest/under-the-hood.html))
- **Uniqueness on a host**: The same Application ID can be simultaneously installed across:
  - multiple **branches** (e.g., `stable` and `beta`),
  - multiple **architectures** (e.g., `x86_64` and `i386`), and
  - multiple **installations** (`system`, `user`, and named extra installations `system (<id>)`).
- Therefore, **`application` alone is not unique on a host**. The natural stable unique key is **`(installation, application, arch, branch)`** (equivalently `(installation, ref)`), with `origin` (remote name, e.g., `flathub`), `name`, and `version` as descriptive metadata. (Note that `version` changes on routine app updates and must not be part of identity for addition-only drift tracking.)

#### When `flatpak` Is Not Installed on the Host
- The `flatpak` executable is absent from `$PATH`, so `exec.LookPath("flatpak")` fails with `exec.ErrNotFound` (`ENOENT`).
- `/var/lib/flatpak` and `~/.local/share/flatpak` typically do not exist (though residual directories can remain if the `flatpak` package was removed without purging data).
- Crumb's `flatpak` Source should detect `exec.ErrNotFound` distinctly from execution failures (non-zero exit / parse error) so the Spec's resilience semantics can treat an uninstalled `flatpak` cleanly (e.g., absent/unavailable source yielding zero items without failing `crumb` or `crumb init`).

---

## 3. Summary of Primary Sources

- `nvm-sh/nvm` repository:
  - [`README.md`](https://github.com/nvm-sh/nvm/blob/master/README.md) (installation, XDG, shell-function note, environment variables, global package migration)
  - [`install.sh`](https://github.com/nvm-sh/nvm/blob/master/install.sh) (`nvm_default_install_dir`, `nvm_install_dir`, profile snippet)
  - [`nvm.sh`](https://github.com/nvm-sh/nvm/blob/master/nvm.sh) (`NVM_DIR` auto-detection, `nvm_version_dir`, `nvm_version_path`, `nvm_change_path`, `nvm_strip_path`, `nvm_auto`, `nvm use`, `nvm deactivate`)
  - [`nvm-exec`](https://github.com/nvm-sh/nvm/blob/master/nvm-exec)
- Node.js & npm:
  - [`nodejs/node` `tools/install.py`](https://github.com/nodejs/node/blob/main/tools/install.py) (bundled `node`, `npm`, `npx`, `corepack` symlinks)
  - [`nodejs/node` v22.x `doc/api/corepack.md`](https://github.com/nodejs/node/blob/v22.x/doc/api/corepack.md) and [`CHANGELOG_V25.md`](https://github.com/nodejs/node/blob/main/doc/changelogs/CHANGELOG_V25.md) (Corepack bundling lifecycle and removal in Node.js v25)
  - [npm Docs — Folders (`npm/cli` `folders.md`)](https://docs.npmjs.com/cli/v11/configuring-npm/folders) (Unix `{prefix}/lib/node_modules` and `{prefix}/bin` symlink conventions)
- Flatpak:
  - [Flatpak Documentation — Conventions](https://docs.flatpak.org/en/latest/conventions.html), [Using Flatpak](https://docs.flatpak.org/en/latest/using-flatpak.html), [Under the Hood](https://docs.flatpak.org/en/latest/under-the-hood.html), [Command Reference](https://docs.flatpak.org/en/latest/flatpak-command-reference.html)
  - `flatpak/flatpak` man page sources: [`doc/flatpak.xml`](https://github.com/flatpak/flatpak/blob/main/doc/flatpak.xml), [`doc/flatpak-list.xml`](https://github.com/flatpak/flatpak/blob/main/doc/flatpak-list.xml), [`doc/flatpak-installation.xml`](https://github.com/flatpak/flatpak/blob/main/doc/flatpak-installation.xml)
  - `flatpak/flatpak` implementation: [`app/flatpak-builtins-list.c`](https://github.com/flatpak/flatpak/blob/main/app/flatpak-builtins-list.c), [`app/flatpak-table-printer.c`](https://github.com/flatpak/flatpak/blob/main/app/flatpak-table-printer.c), [`app/flatpak-tty-utils.c`](https://github.com/flatpak/flatpak/blob/main/app/flatpak-tty-utils.c), [`common/flatpak-dir.c`](https://github.com/flatpak/flatpak/blob/main/common/flatpak-dir.c), [`profile/flatpak.sh`](https://github.com/flatpak/flatpak/blob/main/profile/flatpak.sh), [`profile/flatpak.csh`](https://github.com/flatpak/flatpak/blob/main/profile/flatpak.csh), [`profile/flatpak.fish`](https://github.com/flatpak/flatpak/blob/main/profile/flatpak.fish), [`NEWS`](https://github.com/flatpak/flatpak/blob/main/NEWS)
