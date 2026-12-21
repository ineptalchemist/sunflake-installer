# Sunflake installer session — 2026-10-24/25

A factual record of the first attempt at the semi-autonomous installer, why it
failed, and what was learned. The replacement plan that followed (and was
dropped) is [`sunflake-installer-v2-plan.md`](sunflake-installer-v2-plan.md).
The v1 design note is
[`sunflake-installer-automation.md`](sunflake-installer-automation.md).

Status: **historical record (2026-10-24/25).** The v1 installer was abandoned,
v2 was dropped, and the manual `nixos-install --flake` path became the runbook.
The laptop was reinstalled from the minimal ISO on 2026-10-26 with plain
systemd-boot and usable accounts; see [`../docs/install.md`](../docs/install.md).
The sections below describe the state at the time of the attempt.

## Outcome in one paragraph

The offline ISO built and booted, and Lanzaboote installed and booted. The
automatic installer failed at disko because its generated config used `imports`,
which disko's plain-file mode ignores. The manual fallback (host `_disko.nix`
plus `nixos-install --system`) installed the system, but it was run with
`--no-root-passwd` and the user password was written before the first boot
created the account. The result was a machine that reached SDDM with both
`user` and `root` locked. Password resets from the live USB did not produce a
working login, and the user chose a hard reset.

## Artifacts

| Item | Value |
|---|---|
| v1 ISO | `~/isos/sunflake-installer.iso` |
| Size | 3.6 GB |
| SHA-256 | `90e35f03b9210520b3f7d8485cd566996fb73ae9052f93ecb64d31aaa9e4822f` |
| Nix output | `result -> /nix/store/4kg3vdd65hldbjlx4vw7c9x5zd0y5r6k-nixos-minimal-...iso` |
| Target system | `/nix/store/gqvpyhprfqnzh4c54airha707wkf8k52-nixos-system-portable-26.05.20261015.26f4107` |
| Home generation | `/nix/store/j1g5bif1ywid07c7hdbz2vhx12n1wih3-home-manager-generation` |

The ISO carries the `portable` system closure (7.2 GB uncompressed), the
pre-built home generation (4.5 GB), `/iso/sunflake`, and `/iso/repos/*` for the
five private inputs. The install is offline: `nixos-install --system` copies the
closure from the ISO store.

## What was built (v1)

- `flake.nix`: added `lanzaboote` at `v1.2.0`, following the pinned nixpkgs.
- `modules/features/secureboot/default.nix`:
  - Lanzaboote enabled; systemd-boot forced off.
  - `configurationLimit = 5`; `autoGenerateKeys`; `autoEnrollKeys` with
    `autoReboot = true`, Microsoft keys, firmware built-in keys.
  - `sbctl` and `sunflake-secureboot` on the system.
- `modules/features/secureboot/sunflake-secureboot.sh`:
  - TPM2 PCR 7 enrollment for root (`/dev/nvme0n1p2`); optional `--vault`
    (`/dev/nvme0n1p3`); refuses unless `Secure Boot: enabled (user)`.
- `modules/installer/sunflake-install.sh`:
  - tty1 autostart, disk selection by typed name, generated xkcdpass secrets,
    receipt, disko wrapper, `nixos-install --system`, pre-boot `chpasswd`,
    repo copy, optional token, home-generation copy, poweroff.
  - Marker `/run/sunflake/started` written before any prompt.
- `modules/installer/default.nix`:
  - `sunflakeInstall` as a `writeShellApplication`.
  - Autologin root; `/root/.bash_profile` execs the installer on tty1 only.
  - `isoImage.storeContents` includes installer + target + home generation.
  - ISO exposed as **top-level `flake.installerIso`**, not
    `perSystem.packages.installerIso` (see recursion below).
- Docs: `docs/install.md` automatic section, `README.md` first-install section.

## Timeline

1. Researched Lanzaboote vs Limine. Lanzaboote v1.2.0 evaluated against the
   pinned 26.05 nixpkgs; chosen for maturity, staged auto-enrollment, and the
   measured-boot upgrade path.
2. Built the offline ISO and copied it to `~/isos` as a real file (Rufus cannot
   use a Nix symlink).
3. USB confusion: the target USB was an old NixOS installer (MBR, ISO9660 +
   3 MB FAT12 ESP). Windows could not read it; `wsl --mount` failed
   (`ERROR_INVALID_DRIVE`, "Removable media cannot be set to offline").
   `usbipd-win` attached it to WSL; a privileged Docker container mounted the
   two partitions read-only because WSL `sudo` is not passwordless.
   - The ESP contained only `secure-boot-recovery.txt`, not the key archive.
   - The recovery text named the real archive:
     `/root/sbctl-keys-2026-10-24.tar.gz` on the old NixOS root.
   - The archive was not on the USB; it was lost when disko later wiped the old
     root. The ESP copy is at `~/pk-backup/secure-boot-recovery.txt`.
4. Wrote the new 3.6 GB ISO to the USB with Rufus in DD mode.
5. First automatic install:
   - Booted the ISO; `sunflake-install` reached the receipt and `recorded`.
   - Then exited to a root shell. The marker prevented a loop.
   - `/run/sunflake/disk.nix` remained; `/mnt` was not mounted.
   - The first manual `disko` invocation printed the wrapper's help because the
     path was lost / not passed.
   - With the path, disko failed:
     ```
     error: the option 'type' was accessed but has no value defined
     ```
     at `disko.devices.disk.main.content`.
6. Root cause: disko's plain-file path does
   `import diskoFile` and then reads `cfg.disko.devices`; it does **not** call
   `evalModules`, so a wrapper's `imports` list is ignored. The wrapper only
   contributed the password-path overrides; `content.type = "gpt"` from the
   host file never arrived.
7. Manual disko with the host `_disko.nix` and `--yes-wipe-all-disks`
   succeeded. `--yes-wipe-all-disks` was missing in the automatic script and is
   required for unattended destroy mode.
8. `nixos-install --system` was run manually with `--no-root-passwd`; the system
   installed and Lanzaboote installed successfully. The battery died before the
   post-install password/repo/home steps.
9. On first boot the machine reached SDDM, but `user` and `root` were locked.
   - `--no-root-passwd` left root locked.
   - The pre-first-boot `chpasswd` did not produce a usable user password.
   - NixOS creates the user database during first-boot activation; writing the
     password before that is unreliable.
10. Live-USB password resets (interactive `passwd` after verifying the account
    existed) still did not produce a working login. The user chose a hard reset.
11. A later `nixos-install` attempt failed with:
    ```
    path "/root" does not contain a 'flake.nix' file. searching up.
    error: could not find a flake.nix file
    ```
    because `SYSTEM` was empty and `--system ""` made nixos-install fall back to
    flake discovery in `/root`.
12. Firmware: LG Gram InsydeH2O, Secure Boot disabled, Custom mode enabled,
    PK reported empty, but the UI still showed “Setup Mode: Disabled”. The
    authoritative check is `bootctl status` / `sbctl status` on the live system
    (`Secure Boot: disabled (setup)` vs `disabled (disabled)`).

## Second attempt (v2, 2026-10-25): the offline gap

The v2 ISO reached the install but the automatic installer failed inside
`nixos-install`. With no network, the screen filled with `could not find host`
errors and the install stopped before setting the root password.

Root cause: `nixos-install --system` runs `nix-env --store /mnt --set "$SYSTEM"`,
and that store cannot see the live squashfs store, so it substitutes the whole
closure from `cache.nixos.org`. With no network, every path is a DNS failure.
The v1 install only appeared to work because the laptop had network, which
silently downloaded the closure; the "offline" claim was never true.

Fix in `modules/installer/sunflake-install.sh`: before `nixos-install`, copy the
closure with `nix copy --no-check-sigs --to "local?root=/mnt" "$SYSTEM"`. `nix
copy` reads the live store, so the copy is local; `nixos-install` then finds the
closure in `/mnt` and downloads nothing. A `test -e "/mnt$SYSTEM"` guards it.

The ISO was rebuilt with this fix. The offline path still needs an end-to-end
test on the laptop (or QEMU) with networking disabled.

### The auto-installer was dropped

The fixed ISO still tried to fetch material and failed, so the pre-built-closure
approach was abandoned on 2026-10-25. The installer ISO is now a minimal live
system that carries the flake (`/iso/sunflake`) and the private inputs
(`/iso/repos/*`) plus `disko`; it carries no pre-built system. The install is a
normal `nixos-install --flake`, built from the sources on the stick with the
network supplying the public packages. `modules/installer/sunflake-install.sh`
and the `sunflakeInstall` derivation are gone.

## Root causes

1. **Disko wrapper imports ignored.** Plain-file mode imports the file and reads
   `cfg.disko.devices`; `imports` is not evaluated. A wrapper must return a
   complete merged attrset (`lib.recursiveUpdate`), or the host file must be
   used directly.
2. **Missing `--yes-wipe-all-disks`.** Unattended destroy mode needs it.
3. **Passwords set before the user exists.** `chpasswd` before first boot is
   unreliable; the user database is a first-boot activation artifact. This
   applies to both the user and, when `--no-root-passwd` is used, root.
4. **`--no-root-passwd` with no fallback.** Root is locked until something sets
   it. There is no console recovery without a live environment.
5. **`SYSTEM` empty not guarded at the call site.** `nixos-install --system ""`
   falls into flake mode and looks for `flake.nix` in the current directory.
6. **Flake recursion.** `portable` references `self.packages.rebuild`; putting
   `installerIso` in `packages` forced the installer while evaluating
   `portable`. The ISO is now a top-level `flake.installerIso` output.
7. **Firmware labels.** “Setup Mode: Disabled” can be shown while PK is empty
   and Secure Boot is off. Verify with `bootctl status` / `sbctl status`.
8. **Removable-media handling.** `wsl --mount` does not support the removable
   USB; `usbipd-win` + a read-only Linux mount works. Rufus needs the real ISO
   file, not a symlink, and “List USB Hard Drives” may be required.

## Commands that worked

```sh
# Live USB, tty2:
disko --mode destroy,format,mount --yes-wipe-all-disks \
  /iso/sunflake/modules/hosts/portable/_disko.nix

SYSTEM=$(find /nix/store -maxdepth 1 -type d -name '*-nixos-system-portable-*' -print -quit)
nixos-install --root /mnt --no-channel-copy --system "$SYSTEM"
```

The manual install path is sound. The missing pieces were password provisioning
and the automatic wrapper.

## Source state at the time (2026-10-25)

In `~/projects/sunflake` (dirty, mostly staged; no commit):

- `modules/installer/sunflake-install.sh` now has:
  - the `recursiveUpdate` wrapper (verified to evaluate with `content.type = "gpt"`);
  - `--yes-wipe-all-disks`;
  - the v2 account flow (root prompt, hashed user password staged for first boot);
  - the explicit `nix copy` of the system closure to `/mnt` before
    `nixos-install` (the offline fix).
- The ISO was rebuilt with the v2 script; the old `~/isos/sunflake-installer.iso`
  is the v1 image and is still broken.
- `modules/features/secureboot` and the flake input are in place.
- `docs/install.md` and `README.md` still described the v1 automatic path at
  that point; they were updated for the minimal-ISO path on 2026-10-26.

## Files and artifacts to preserve

- `modules/installer/sunflake-install.sh` — v1 script; v2 starts from it.
- `modules/installer/default.nix` — ISO wiring and top-level output.
- `modules/features/secureboot/*` — keep; works.
- `plan/sunflake-installer-automation.md` — v1 design; superseded for the
  password flow.
- `~/pk-backup/secure-boot-recovery.txt` — old recovery checklist; describes
  the previous key set, not v2.
- The old `sbctl` key archive was lost with the old root; the new install
  generates a new set.

## Open items at the time (2026-10-25)

- v2 first-boot password service and installer changes.
- Rebuild and QEMU/OVMF test.
- Reinstall the laptop with v2, or finish the current hard reset manually.
- Back up the new `/var/lib/sbctl` after first boot.
- Update `docs/install.md`/`README.md` once v2 is tested.

## Do not repeat

- Do not use the v1 USB’s automatic installer; it will fail at disko.
- Do not set account passwords before first boot.
- Do not use `--no-root-passwd` without a first-boot password mechanism.
- Do not put `installerIso` back under `packages`.
- Do not clear `dbx` or “Restore Factory Keys” in firmware.
- Do not trust the firmware’s “Setup Mode” label; use `bootctl status`.
- Do not assume the old key archive is on the USB; it lives on the old root.
