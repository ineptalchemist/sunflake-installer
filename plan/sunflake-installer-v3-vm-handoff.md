# Handoff: test sunflake installer in QEMU/OVMF

For an agent running on the Linux host (outside buddybox), with access to the
same checkout and to KVM. No physical target disk is used: the end-to-end test
installs onto a temporary, sparse qcow2 disk created by the test harness.

## Goal

Run the installer ISO's smoke test first, then the end-to-end test if smoke
passes. Fix defects in the installer or tests, report results, and stop before
writing a real USB or touching a real disk.

## Current implementation

- Plan: `plan/sunflake-installer-v3-plan.md`.
- ISO: top-level `.#installerIso`.
- CLI/TUI package: `.#packages.x86_64-linux.sunflake-install`.
- Installable host profiles: `tower-amd` (listed first) and `tower-nvidia`.
- VM tests: top-level `.#installerTests.smoke` and
  `.#installerTests.e2e`, defined in `nix/tests/vm.nix`.
- The tests require KVM. The current sandbox has no usable `/dev/kvm`, so they
  have only been evaluated here, not run.
- The ISO and both tower system closures have built. Go unit tests and `go vet`
  pass. The installer package's `hosts` command prints both host profiles.

## Before running

1. Use the existing sunflake checkout/branch containing this work. The flake
   reads its **staged Git tree**; these changes are staged. Do not run
   `git add -A`, reset, clean, or otherwise alter the index broadly. In
   particular, leave the existing unstaged edits in
   `modules/features/flatpak/default.nix` and `modules/system/fonts/default.nix`
   alone. If you need to stage a fix, stage only the files you changed.
2. Confirm KVM is accessible to the Nix build worker. Check `/dev/kvm` and
   `nix show-config | grep -E '^(system-features|sandbox|trusted-users)'`;
   don't globally disable Nix sandboxing or change daemon configuration just
   to run this test.
3. Ensure the build host has internet for the end-to-end test and enough free
   memory (8 GiB for its VM) and disk space (reserve at least 25 GiB in the
   Nix store and the build temp area). The VM disk is 256 GiB sparse; it does
   not consume that amount unless written.
4. Read the test file and the plan before changing test assumptions. The
   end-to-end test writes only to a disposable VM disk; it does not touch the
   host's disks.

## Commands

Run the smoke test first. It boots the ISO with OVMF, checks that tty1 launches
the TUI, leaves it with Ctrl-C, starts a serial shell, and tests the host list,
read-only dry run, and destructive-confirmation refusal. It does not partition
the VM disk.

```sh
nix build -L .#installerTests.smoke
```

If smoke passes, run the end-to-end test. It installs `tower-amd` onto the
blank virtual disk, reboots it, enters the `cryptroot` passphrase, and logs in
as `user`. (`vault` is not asked for at boot: sunflake marks it `noauto`, and
/data is unlocked on demand with the vault passphrase.) The test must fetch
the system closure through QEMU user networking; the Nix build sandbox has no
network, so disable sandboxing for this one build only:

```sh
nix build -L .#installerTests.e2e --option sandbox false
```

If the daemon rejects the per-command sandbox option, stop and report that
policy blocker. Do not change global Nix settings; ask the machine owner to run
the command as an appropriately trusted Nix user.

## Acceptance

### Smoke

- ISO boots through UEFI/OVMF and tty1 displays the TUI.
- Ctrl-C returns to a shell.
- `sunflake-install hosts` includes both tower profiles.
- `run --dry-run` mentions `disko` and `nixos-install`, exits 0, and leaks none
  of the fixture secrets.
- A wrong `WIPE` confirmation exits 2 before disk operations.

### End-to-end

- The engine completes disko and `nixos-install` on the temporary target disk.
- The generated hardware config replaces the placeholder in the working copy.
- The staged password hashes and repo copy exist under `/mnt`.
- After reboot, LUKS unlock succeeds, the `user` password works, and the
  first-boot service removes its password file.

The test uses serial console helpers and some OCR for the tty1 autostart. If a
failure is environmental, capture the failing subtest, relevant `nix log`
output, screenshots/artifacts, and the `/run/sunflake/install.log` from inside
the VM if available. Do not weaken assertions merely to make the test green.

## If something fails

- Preserve the first failure and its logs before retrying.
- For a TUI/unit issue, run:

  ```sh
  nix develop .#installer -c sh -c 'cd src && go test ./... && go vet ./...'
  ```
- For Nix evaluation, run `nix eval .#installerTests --apply builtins.attrNames`
  and evaluate the relevant test `.drvPath` before rebuilding.
- Make the smallest correction, stage only the changed files, rerun Go tests,
  then smoke, then e2e.
- Never write `result/iso/*.iso` to a physical device as part of this handoff.

## Report back

Include the exact commands and exit statuses, whether smoke and e2e passed,
subtest output/screenshots for failures, any code changes, and any remaining
hardware-only risks. The towers' hardware configs are generated during install;
neither real tower has been boot-tested yet.
