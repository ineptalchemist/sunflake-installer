# Sunflake installer v4 - refined flow, retro TUI

Status: **in progress (2026-12-18).** Builds on
[`sunflake-installer-v3-plan.md`](sunflake-installer-v3-plan.md) (engine + TUI
that installs a working tower). v4 is about the *experience* and the *finish*:
a stylish retro TUI that walks a person through the whole install, and an
install that ends in a working sunflake desktop.

## Goal

Boot the ISO, answer a guided sequence (network, host, disk, passphrases,
accounts, review), watch the install run step by step, and land on a desktop.
SSH is enabled on the install ISOs only (`installer-ssh`); installed systems
keep their own sshd policy.

## Scope

In:

- Retro visual theme (phosphor palette, boxed screens, ASCII banner, key hints).
- Guided flow with back navigation and per-screen validation:
  splash -> network -> host -> disk -> confirm wipe -> passphrases ->
  accounts -> review -> running (live step progress) -> result.
- Disk screen over `lsblk`: model, size, serial; the installer's own disk is
  marked and not selectable; a disk with partitions or mounts is flagged.
- Live install progress: the engine reports each step's start/done/failure to
  the TUI.
- Docs and plan consolidation.

Out (later): a GUI, offline install, `portable`/`server` hosts, custom
usernames (the system assumes `user`, uid 1001).

## The contract

Frozen interfaces; children build against these, not each other's code.

```go
// internal/engine/engine.go
type Event struct {
    Index int    // 0-based step index
    Total int    // len(steps)
    Title string // the step's one-line description
    Kind  string // "start", "done", or "fail"
    Err   error  // set when Kind == "fail"
}

type Options struct {
    // ... existing fields unchanged ...
    Progress func(Event) // may be nil; called from Run's goroutine
}
```

- `engine.Run` keeps its signature and exit semantics; `Progress` is optional.
- The TUI drains progress events from a channel into Bubble Tea messages; it
  never calls `engine.Run` on the UI goroutine.
- The answers file shape stays as in v3 (`host`, `disk`, `confirm`,
  `luksPassphrases`, `rootPassword`, `userPassword`).
- `hosts.Host` and the embedded host table stay as they are.

## Layout

| path | owner | role |
| --- | --- | --- |
| `modules/installer/src/internal/theme/` | tui-theme | palette, styles, banner |
| `modules/installer/src/internal/tui/` | tui-theme | model + one file per screen |
| `modules/installer/src/internal/engine/` | engine-progress | engine, steps, Event |
| `modules/installer/src/internal/answers/`, `hosts/`, `lsblk/` | engine-progress | shared inputs |
| `modules/installer/default.nix`, `_package.nix`, `_disko-wrapper.nix` | lead | flake-parts module |
| `modules/checks/installer*/`, `docs/install.md` | lead | checks and docs |

## Checks

- `nix develop .#installer -c sh -c 'cd modules/installer/src && go test ./...'`
- `nix build .#checks.x86_64-linux.installer`
- `nix build .#installerTests.smoke` (KVM; boots the ISO, runs the engine with
  `--dry-run`)
- `nix build .#installerTests.e2e` (opt-in, slow)
- Hardware: install onto tower-amd's spare disks (`sda`, `sdb` - never `sdc`,
  the system disk), boot the result, and check the desktop.

## Hardware loop

1. Build the ssh-enabled ISO here; copy it to the tower.
2. Write it to a USB stick; boot it with `efibootmgr -n` (one-shot) + reboot.
3. SSH into the live installer; run `sunflake-install run --answers ...`.
4. Reboot into the installed disk; verify over ssh; hand the desktop to the
   person.
