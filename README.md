# macdr (`mdr`) — v1.1.0

Personal macOS workstation maintenance, APFS storage forensics, baseline doctor, tiered cleanup, and 5-signal clean application uninstaller written in Go with BubbleTea interactive TUIs.

## Install

```bash
make install
```

Installs `macdr` and the `mdr` symlink alias to `~/.local/bin`.

To run all tests (with `-race`) and build locally:

```bash
make test
make build
```

## Global Flags

- `--dry-run`: Preview actions with strictly zero mutations (no deletions, no mutating system commands).
- `--json`: Emit strictly valid indented JSON wrapped in a uniform `Envelope` (`schema_version: "1.0"`) with zero ANSI escape sequences. Never starts BubbleTea.
- `--config <path>`: Override configuration YAML path (defaults to `~/.config/macdr/config.yaml` or `$MACDR_CONFIG`).

## Interactive TUI (`mdr`)

Running `macdr` (or `mdr`) with no subcommand inside an interactive TTY launches the main BubbleTea menu:

- **Baseline Doctor** — 6-domain audit
- **Space Explorer** — APFS 4-metric ledger + interactive directory drill-down
- **Tiered Cleanup** — dry-run preview → confirmation → live cleanup
- **App Uninstaller** — searchable app picker → 5-signal checklist with locked guards
- **Orphan Scanner** — scan `~/Library` residuals → opt-in checklist

In non-TTY shells (or with `--json`), `macdr` safely falls back to help / deterministic output.

### TUI Keybindings

| View | Keys |
| --- | --- |
| Main Menu | `↑`/`↓` or `j`/`k` move • `Enter` select • `q`/`Esc` quit |
| Checklist | `↑`/`↓` or `j`/`k` move • `Space` toggle (locked items ignored) • `a` toggle all unlocked • `Enter` confirm • `q`/`Esc` cancel |
| App Picker | Type to filter • `Backspace` erase • `↑`/`↓` (`Ctrl+N`/`Ctrl+P`) move • `Enter` select • `Esc` cancel |
| Space Explorer | `↑`/`↓` or `j`/`k` move • `Enter`/`→`/`l` drill in • `Backspace`/`←`/`h` parent • `q`/`Esc` quit |

## Commands

### 1. Disk Space & SSD Health (`space`)

```bash
mdr space                # APFS capacity, swap, SMART health, local snapshots, watchlist, top dirs
mdr space --tui          # Interactive BubbleTea directory drill-down explorer
mdr space ~/Downloads    # Scan depth-1 entries under a specific path
mdr space --top 30 --json
```

### 2. Workstation Baseline Doctor (`doctor`)

```bash
mdr doctor
mdr doctor --fix --dry-run
mdr doctor --fix         # HITL confirmation per fixable WARN/FAIL check
mdr doctor --json
```

Domains audited:
1. `telemetry` — `/etc/hosts` IPv4/IPv6 blocks + `dscacheutil` resolution + must-allow list.
2. `timemachine` — Manual `AutoBackup == false`, required exclusions across users, local APFS snapshots.
3. `spotlight` — `VolumeConfiguration.plist` exclusions (graceful `SKIP` if unreadable).
4. `power` — `pmset -g custom` AC Power (`powernap=0`, `womp=0`) and `pmset -g assertions`.
5. `write_pim` — 7-day `.diag` write spikes, AddressBook `.abcdi` leaks, read-only `Accounts4.sqlite` check (graceful `SKIP` without Full Disk Access; never auto-fixed).
6. `misc` — System Settings red badge (`com.apple.systempreferences.plist`) and `adb server` health.

### 3. Tiered Cleanup (`clean`)

```bash
mdr clean --dry-run
mdr clean --go --uv
mdr clean --projects --stale-days 30
mdr clean --projects --yes
mdr clean --dry-run --json
```

- **Tier 1 (Package Managers)**: `brew`, `conda`, `pip`/`pip3`, `npm` (checks `~/.npm` for root-owned entries before running), plus optional `--go` and `--uv`.
- **Tier 2 (AI & Desktop Caches)**: Cursor ShipIt, Codex temp install directories, oversized Gemini task logs, Claude Desktop caches (gated on `Claude` process stopped). Large VM/recording paths are reported read-only as advisories and never deleted.
- **Tier 3 (`--projects`)**: Detects stale build artifacts (`node_modules`, `.venv`, `target`, `dist`, `.next`) in inactive project directories, verifies project markers (`package.json`, `Cargo.toml`, `pyvenv.cfg`, etc.), skips git-tracked artifacts (fail-closed via `git ls-files`), and requires confirmation (or `--yes`).

### 4. 5-Signal Clean Uninstaller & Orphan Scanner (`uninstall`)

```bash
mdr uninstall                      # Interactive searchable app picker (TTY)
mdr uninstall Cursor --dry-run     # Full 5-signal plan & dry-run preview
mdr uninstall Cursor               # Interactive checklist (Trash-first default)
mdr uninstall Cursor --purge       # Permanently delete instead of Trash
mdr uninstall Cursor --json        # Read-only JSON plan (add --yes to execute)
mdr uninstall --orphans            # Scan ~/Library residuals (unchecked by default, Trash-first)
mdr uninstall --orphans --dry-run --json
mdr uninstall --orphans --select ~/Library/Caches/com.example.old --yes  # Explicit non-interactive removal (blind --yes is refused)
```

Five-signal detection:
1. **`Info.plist` evidence** across `~/Library/*` and `/Library/Application Support/*`, with depth-3 recursive app discovery (no bundle/symlink descent) and longest-BundleID-prefix sibling protection (e.g. `Chrome` never sweeps `Chrome Canary` assets).
2. **Fail-closed `codesign` TeamID reference counting** to protect shared `Group Containers/<TeamID>.*` when sibling apps remain installed or when `codesign` fails on another app (`team_id_uncertain`).
3. **Homebrew Cask & safe `pkgutil` receipts** (delegates `.app` removal to `brew uninstall --cask`; queries `--only-files` plus strictly owned `--only-dirs` at depth >= 3 so shared BOM ancestors like `/Library/Audio` or `/usr/local/bin` are never targeted, and defaults `pkg_file` entries to unselected).
4. **Running processes, LaunchAgents/Daemons & CLI symlinks** (polls graceful `osascript` quit before removing user data, uses strict token-boundary Launchd matching, and runs `launchctl bootout` before removing user plists).
5. **`shared_guards` double-lock** (e.g., Logic Pro protects GarageBand `Instrument Library` and `Apple Loops`, preventing deletion of either protected paths or their parent directory and locking them inside `safety.Gate`).

### Configuration

```bash
mdr config init
mdr config show
mdr config show --json
```

## JSON Output Contract (`--json`)

Every `--json` command emits a uniform `Envelope`:

```json
{
  "schema_version": "1.0",
  "command": "uninstall",
  "generated_at": "2026-12-19T23:55:00+01:00",
  "dry_run": true,
  "host_os": "darwin/arm64",
  "data": {}
}
```

## Safety Model

- Every file deletion or relocation routes exclusively through `internal/safety.Gate.Execute(...)`.
- Protected system roots, shared structural directories (`/Library/Audio*`, `/Library/Frameworks`, `/usr/local/*`, `/opt/homebrew/*`), keychains, SSH/GPG directories, symlink escapes, TOCTOU parent directory identity changes, and active `shared_guards` prefixes are hard-blocked.
- Non-home directories require matching `OwnerTokens` (enforced even in `--dry-run`). Built-in safety baselines (`OrphanIgnoreNames`, `TelemetryMustAllowHosts`, `SharedGuards`) are union-merged and cannot be erased by partial user YAML configs.
- Trash-first default for `.app` bundles, user/app data, system-domain artifacts (never purged even with `--purge`), and all orphan scans, using native macOS Finder "Put Back" Trash (`NSFileManager trashItemAtURL`) when running as a regular user.
- Non-interactive `uninstall --orphans --yes` refuses blind bulk deletion and requires explicit `--select <path>`.
- `--dry-run` guarantees zero file deletions and zero mutating system commands.
- Zero PII is hardcoded in source code; all paths and baselines are resolved dynamically (honoring `SUDO_USER` under `sudo`) or via YAML.
