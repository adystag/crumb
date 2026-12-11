# Research nvm and flatpak discovery mechanisms on Linux

Type: research
Status: resolved

## Question

How do `nvm` and `flatpak` lay out and expose installed binaries and applications on Linux according to their primary documentation and implementations?

Specifically, surface the facts needed to design Crumb's built-in `nvm` and `flatpak` Sources and item identity model:

1. **`nvm` on Linux**:
   - How is the nvm root directory located (`$NVM_DIR`, XDG default `~/.config/nvm`, legacy `~/.nvm`)?
   - Where are installed Node versions and their binaries stored (e.g., `$NVM_DIR/versions/node/<version>/bin`)?
   - Which binaries inside a version's `bin/` are bundled with Node (`node`, `npm`, `npx`, `corepack`) vs globally installed packages (`npm install -g`), and how are global npm packages structured (e.g., symlinks into `../lib/node_modules/...`)?
   - How does `nvm` interact with `$PATH` (active version added to `$PATH` by the `nvm.sh` shell function, while inactive versions are NOT on `$PATH`)?
   - Does `nvm` have an executable binary or is it strictly a shell function?

2. **`flatpak` on Linux**:
   - What is the authoritative CLI and/or filesystem mechanism to list user-installed applications vs runtimes/extensions (e.g., `flatpak list --app` columns/options, `--user` vs `--system`)?
   - Where do Flatpak exported binaries and `.desktop` files live (`/var/lib/flatpak/exports/bin`, `~/.local/share/flatpak/exports/bin`, custom installations) and are they typically on `$PATH`?
   - What stable identifier does Flatpak use (Application ID like `org.mozilla.firefox`, branch, origin, installation scope) and how does it behave if `flatpak` is not installed on the host?

Save findings with primary-source citations to `.scratch/crumb-v1/research/nvm-and-flatpak-discovery.md` and link it in the `## Answer` section.

## Answer

Full primary-source findings and citations are captured in [nvm-and-flatpak-discovery.md](../research/nvm-and-flatpak-discovery.md).

### Key Facts for Crumb Design

1. **`nvm` on Linux**
   - **Strictly a shell function (no binary)**: `nvm` is defined by sourcing `$NVM_DIR/nvm.sh`; `which nvm` does not work and `exec.Command("nvm", ...)` is impossible. Crumb should discover `nvm` directly from the filesystem.
   - **Root location (`$NVM_DIR`)**: `$NVM_DIR` takes precedence; when unset, `nvm`'s installer defaults to `$XDG_CONFIG_HOME/nvm` if `$XDG_CONFIG_HOME` is non-empty, otherwise `$HOME/.nvm` (Crumb should also defensively check `~/.config/nvm` as a fallback).
   - **Storage layout**: Modern Node.js (`>= v0.12.0`) installs live at `$NVM_DIR/versions/node/<version>/bin` with isolated per-version global packages in `../lib/node_modules/<pkg>` (or `@scope/<pkg>`). Legacy Node `< v0.12.0` (`$NVM_DIR/<version>/bin`) and `io.js` (`$NVM_DIR/versions/io.js/<version>/bin`) also exist in `nvm.sh`.
   - **Bundled vs. global binaries**: `bin/node` is a compiled ELF binary, while `bin/npm`, `bin/npx`, and `bin/corepack` (bundled in Node v14.19/v16.9–v24.x; removed in Node v25.0.0) are **all symlinks into `../lib/node_modules/...`** just like `npm install -g` binaries—so symlink checking alone cannot separate bundled tools from user-installed globals.
   - **`$PATH` interaction**: `nvm use` prepends/replaces only the **single active** version's `bin/` in `$PATH` (and exports `NVM_BIN`). Inactive versions are never on `$PATH`, while the active version overlaps with Crumb's `$PATH` Source.

2. **`flatpak` on Linux**
   - **Authoritative CLI**: `flatpak list --app --columns=application,arch,branch,origin,installation` lists applications only (excluding runtimes/extensions) across all installations (`user`, `system`, and custom `/etc/flatpak/installations.d/*.conf` installations) in **headerless, unpadded, tab-separated (`\t`)** format whenever stdout is not a TTY (`!isatty(STDOUT_FILENO)`). `--json` was only added in Flatpak 1.17.0, so TSV `--columns` is the portable interface.
   - **Exports and `$PATH`**: Deployed apps create shell wrappers at `<installation>/exports/bin/<app-id>` (one per app ID per installation) and `.desktop` files at `<installation>/exports/share/applications/<app-id>.desktop`. Upstream Flatpak profile scripts (`profile/flatpak.{sh,csh,fish}`) **only** add `exports/share` to `$XDG_DATA_DIRS` and do **not** add `exports/bin` to `$PATH` by default.
   - **Stable identity & absent host**: Because an Application ID (e.g., `org.mozilla.firefox`) can be installed simultaneously across multiple branches, architectures, and scopes (`system`, `user`, `system (<id>)`), the unique host identity is `(installation, application, arch, branch)` (equivalently `(installation, ref)`), with `origin`/`version`/`name` as metadata. When `flatpak` is not installed, `exec.LookPath("flatpak")` returns `exec.ErrNotFound`, which Crumb should handle distinctly from runtime failures.
