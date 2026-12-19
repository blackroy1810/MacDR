# macdr (`mdr`)

Personal macOS workstation maintenance, storage forensics, and baseline doctor CLI written in Go.

## Install

```bash
make install
```

Installs `macdr` and the `mdr` symlink alias to `~/.local/bin`.

To run tests and build locally:

```bash
make test
make build
```

## Usage

Global flags available on all subcommands:

- `--dry-run`: Preview actions with strictly zero mutations.
- `--json`: Emit strictly valid JSON wrapped in a uniform `Envelope` (`schema_version: "1.0"`) with zero ANSI escape sequences.
- `--config <path>`: Override configuration path (defaults to `~/.config/macdr/config.yaml` or `$MACDR_CONFIG`).

### Disk Space & SSD Health

```bash
macdr space              # APFS capacity, swap, SMART health, local snapshots, watchlist, top dirs
macdr space ~/Downloads  # Scan depth-1 entries in a specific directory
macdr space --top 30 --json
```

### Workstation Baseline Doctor (6 Domains)

```bash
macdr doctor
macdr doctor --fix --dry-run
macdr doctor --fix       # Interactive HITL confirmation per fixable WARN/FAIL check
```

Baseline domains audited:
1. `telemetry` — `/etc/hosts` IPv4/IPv6 blocks + `dscacheutil` check + must-allow list.
2. `timemachine` — Manual `AutoBackup == false`, required exclusions across users, local APFS snapshots.
3. `spotlight` — `VolumeConfiguration.plist` exclusions (graceful `SKIP` if unreadable).
4. `power` — `pmset -g custom` AC Power (`powernap=0`, `womp=0`) and `pmset -g assertions`.
5. `write_pim` — Recent `.diag` write spikes, AddressBook `.abcdi` leaks, read-only `Accounts4.sqlite` check (graceful `SKIP` without Full Disk Access; never auto-fixed).
6. `misc` — System Settings red badge (`com.apple.systempreferences.plist`) and `adb server` health.

### Tiered Cleanup

```bash
macdr clean --dry-run
macdr clean --go --uv
macdr clean --projects --stale-days 30
macdr clean --projects --yes
```

- **Tier 1 (Package Managers)**: `brew`, `conda`, `pip`/`pip3`, `npm` (skips and warns if root-owned entries exist in `~/.npm`), plus optional `--go` and `--uv`.
- **Tier 2 (AI & Desktop Caches)**: Cursor ShipIt, Codex temp install directories, oversized Gemini task logs, Claude Desktop caches (gated on `Claude` process not running). Large VM/recording paths (`vm_bundles`, `claude-code-vm`, `browser_recordings`, `ms-playwright`) are reported read-only as advisories and never deleted.
- **Tier 3 (`--projects`)**: Detects stale build artifacts (`node_modules`, `.venv`, `target`, `dist`, `.next`) in inactive project directories and requires confirmation (or `--yes`).

### Configuration

```bash
macdr config init
macdr config show
```

### Uninstall (Phase 2)

`macdr uninstall` is a Phase 2 roadmap placeholder for safe app removal with shared-asset guards and trash-first relocation.

## Safety Model

- Every file deletion or relocation is routed exclusively through `internal/safety.Gate.Execute(...)`.
- Protected system roots, keychains, SSH/GPG directories, iCloud/CloudStorage, and symlink escapes are hard-blocked.
- `--dry-run` guarantees zero file deletions and zero mutating system commands.
- Zero PII is hardcoded in source code; all paths and baselines are resolved dynamically or configured via YAML.
