# Sunflake installer v2 — build plan

Hand-off plan for a fresh agent. The v1 failure record is
[`sunflake-installer-session-2026-10-25.md`](sunflake-installer-session-2026-10-25.md).
The v1 design note is [`sunflake-installer-automation.md`](sunflake-installer-automation.md);
this document supersedes its password flow.

Status: **dropped 2026-10-25.** The offline copy never held (see the session
note), so the auto-installer was replaced by a minimal ISO carrying the flake
and the private inputs, with a normal `nixos-install --flake`. The first-boot
password service and the disko fix remain in the tree; the installer script and
the pre-built-closure ISO are gone.

## Goal

Make the offline ISO install `portable` end to end with minimal prompting, and
guarantee a usable login on first boot. Keep Lanzaboote and Secure Boot
auto-enrollment. The v1 install failure was not Lanzaboote; it was account
provisioning and a broken disko wrapper.

## What v1 got right (keep)

- Offline ISO carrying the `portable` closure and the pre-built home generation.
- `nixos-install --system` from the ISO store; no network during install.
- Lanzaboote module with `autoGenerateKeys` + `autoEnrollKeys` and
  `autoReboot = true`.
- `sunflake-secureboot` TPM2 PCR 7 command.
- tty1 autostart through root autologin and `/root/.bash_profile`.
- `/run/sunflake/started` marker to prevent a failed install from looping.
- Generated secrets + printed receipt; optional token.
- Top-level `flake.installerIso` output (not `packages`) to avoid flake recursion.

## What v1 got wrong (fix)

1. **Disko wrapper used `imports`.** Disko’s plain-file mode runs
   `import diskoFile` and reads `cfg.disko.devices`; it never evaluates
   `imports`. The wrapper must merge the host config itself with
   `lib.recursiveUpdate`, or the host `_disko.nix` must be passed directly.
2. **No `--yes-wipe-all-disks`.** Unattended destroy mode requires it.
3. **Pre-first-boot `chpasswd`.** NixOS creates the user database during the
   first boot activation. Passwords written before that can be lost. Set the
   **user** password from a first-boot systemd service, after activation.
4. **`--no-root-passwd` with no fallback.** Root stayed locked. The v2 installer
   should let `nixos-install` prompt for the root password (one prompt after the
   install), so root always has a working credential.
5. **`SYSTEM` empty not guarded.** `nixos-install --system ""` falls into flake
   discovery in `/root`. Keep the `test -n "$SYSTEM"` guard and stop clearly.
6. **Firmware setup-mode labels.** Verify with `bootctl status` /
   `sbctl status`, not the InsydeH2O “Setup Mode” label.
7. **`nixos-install --system` needs the closure in the target store.** Its
   `nix-env --store /mnt --set` cannot see the live squashfs store, so it
   substitutes the whole closure from `cache.nixos.org` (a wall of
   "could not find host" with no network). Pre-copy with
   `nix copy --to "local?root=/mnt"` before `nixos-install`; that command reads
   the live store, so the copy is local and the install needs no network.

## Design decisions for v2

- **Root:** set interactively by `nixos-install` (drop `--no-root-passwd`). This
  is the proven fallback. The installer prints “set the root password when
  prompted”.
- **User:** generate a password in the installer, print it on the receipt, and
  apply it on first boot with a systemd service that reads a **hashed** entry
  from `/var/lib/sunflake/initial-passwords`. Do not use `chpasswd` before the
  first boot.
- **Hashes at rest:** the installer writes `user:<crypt-hash>` (SHA-512 crypt),
  not plaintext. The plaintext exists only in the receipt/console.
- **Mutable users:** set `users.mutableUsers = true` explicitly so the
  first-boot service’s change persists.
- **Disko:** self-contained wrapper using `lib.recursiveUpdate` and
  `--yes-wipe-all-disks`; source already has this, keep it.
- **Secure Boot:** keep Lanzaboote auto-enroll; firmware must be in setup mode
  at first boot. No pre-signing.
- **Token:** still optional; write it before reboot if supplied.
- **Home generation:** still copied from the ISO to the target; `rebuild home`
  reuses it.

## Task 1 — target-side first-boot password service

New `modules/features/firstboot/default.nix`:

```nix
{ ... }: {
  flake.nixosModules.firstboot = { pkgs, ... }: {
    key = "sunflake:firstboot";

    # The installer writes the hashed entry here; the service removes it.
    systemd.tmpfiles.rules = [ "d /var/lib/sunflake 0700 root root -" ];

    # The user account is created by activation; this runs after it and before
    # the display manager, so the first login uses the generated password.
    systemd.services.sunflake-firstboot-passwords = {
      description = "Apply the installer-generated user password";
      wantedBy = [ "multi-user.target" ];
      before = [ "display-manager.service" ];
      unitConfig.ConditionPathExists = "/var/lib/sunflake/initial-passwords";

      serviceConfig = {
        Type = "oneshot";
        RemainAfterExit = true;
        ExecStart = "${pkgs.writeShellApplication {
          name = "sunflake-firstboot-passwords";
          runtimeInputs = [ pkgs.shadow pkgs.coreutils ];
          text = ''
            set -euo pipefail
            file=/var/lib/sunflake/initial-passwords
            chpasswd -e < "$file"
            rm -f "$file"
          '';
        }}/bin/sunflake-firstboot-passwords";
      };
    };

    # Keep the chpasswd result across later activations.
    users.mutableUsers = true;
  };
}
```

Import it in `modules/hosts/portable/default.nix`:

```nix
self.nixosModules.firstboot
```

Acceptance for this task:

- The service exists in the installed closure.
- It runs before `display-manager.service`.
- The file is removed after a successful `chpasswd`.
- A failed `chpasswd` leaves the file in place and is visible in
  `systemctl status sunflake-firstboot-passwords` / `journalctl -u`.

## Task 2 — installer script changes

`modules/installer/sunflake-install.sh`:

1. Keep the generated-secret receipt but **only generate the user password**
   (and the LUKS passphrases). Root is chosen at the `nixos-install` prompt.
   - The receipt says: “Root password: you will be prompted after the install.”
2. Add `openssl` to the `sunflakeInstall` runtime inputs in
   `modules/installer/default.nix`.
3. After `nixos-install`, compute and write the hashed entry:

```sh
user_hash=$(openssl passwd -6 "$account_user_pass")
install -d -m 700 /mnt/var/lib/sunflake
printf 'user:%s\n' "$user_hash" > /mnt/var/lib/sunflake/initial-passwords
chmod 600 /mnt/var/lib/sunflake/initial-passwords
test -s /mnt/var/lib/sunflake/initial-passwords
```

4. **Remove** the pre-first-boot `chpasswd` block entirely.
5. Copy the system closure into the target store **before** running
   `nixos-install` (see "What v1 got wrong" item 7), and run `nixos-install`
   **without** `--no-root-passwd`:

```sh
say "Copying the pre-built system closure to the target"
nix copy --no-check-sigs --to "local?root=/mnt" "$SYSTEM"
test -e "/mnt$SYSTEM" || die "the system closure was not copied to /mnt"

say "Installing the pre-built system; set the root password when prompted"
nixos-install --root /mnt --no-channel-copy --system "$SYSTEM"
```

6. Keep the self-contained disko wrapper:

```nix
{ lib, ... }:
let
  base = import /iso/sunflake/modules/hosts/portable/_disko.nix;
in
lib.recursiveUpdate base {
  disko.devices.disk.main.device = "/dev/$disk";
  disko.devices.disk.main.content.partitions.cryptroot.content.passwordFile = "/run/sunflake/root.pass";
  disko.devices.disk.main.content.partitions.vault.content.passwordFile = "/run/sunflake/vault.pass";
}
```

and keep `--yes-wipe-all-disks`.

7. Verify before reboot:

```sh
test -s /mnt/var/lib/sunflake/initial-passwords
test -e /mnt/nix/var/nix/profiles/system
```

8. Keep the marker, repo copy, token prompt, home-generation copy, and poweroff.

## Task 3 — ISO wiring

`modules/installer/default.nix`:

- `sunflakeInstall` runtime inputs: add `pkgs.openssl`.
- The target closure now includes `modules/features/firstboot` through
  `portable`, so `isoImage.storeContents` automatically picks it up.
- Keep `isoImage.storeContents = [ config.system.build.toplevel
  portableSystem portableHome ]`.
- Keep `flake.installerIso` as a **top-level** output; do not move it back under
  `packages` (flake recursion with `portable` → `self.packages.rebuild`).
- Keep the tty1 autostart and `/run/sunflake/started` guard.
- Commit or `git add -A` before `nix build .#installerIso`; the ISO embeds the
  tracked tree.

## Task 4 — Secure Boot / firmware

- Keep the secureboot module as-is: Lanzaboote, `configurationLimit = 5`,
  `autoGenerateKeys`, `autoEnrollKeys` with `autoReboot = true`,
  `includeMicrosoftKeys`, `includeFirmwareBuiltinKeys`.
- The firmware must be in **setup mode** (PK absent) at first boot. Verify on the
  live USB:
  ```sh
  bootctl status | grep 'Secure Boot'   # disabled (setup)
  sbctl status                          # Setup Mode: Enabled
  ```
  If `disabled (disabled)`, delete only the PK or reset to setup mode; never
  “Clear All Secure Boot Keys” or “Restore Factory Keys” (`dbx`).
- If auto-enrollment fails, the fallback is:
  ```sh
  sudo sbctl enroll-keys --microsoft --firmware-builtin
  sudo reboot
  ```
  after resetting firmware to setup mode.
- The firstboot password service and the Lanzaboote auto-reboot can occur in
  either order; the password file persists and the service runs on the next
  boot if it did not run before the reboot.

## Task 5 — tests

Run all of these before writing the laptop USB.

1. Static:
   ```sh
   shellcheck modules/installer/sunflake-install.sh
   nix fmt -- --ci
   nix flake check
   nix build .#installerIso
   ```
2. QEMU/OVMF install:
   - Boot the ISO with a writable NVMe/virtio disk.
   - Run the installer; use `SUNFLAKE_DISK=/dev/vda` or the NVMe equivalent.
   - Confirm disko, `nixos-install`, root prompt, user hash file, repo copy.
   - Confirm the ISO install completes offline.
3. First boot in QEMU:
   - LUKS passphrases; Lanzaboote auto-enroll (if OVMF setup mode).
   - SDDM; log in as `user` with the receipt password.
   - `root` console login with the password set at the `nixos-install` prompt.
   - `/var/lib/sunflake/initial-passwords` is gone.
   - `chage -l user` shows a sane account.
4. Failure injection:
   - Remove the hash file before first boot; root still works, user remains
     locked; the installer should have caught the missing file before reboot.
   - Wrong LUKS passphrase: disko fails before formatting or at open; verify the
     error is clear.
5. Secure Boot:
   - OVMF with custom keys/setup mode; verify enrollment and `bootctl status`.
   - Verify the fallback `sbctl enroll-keys` path.
6. USB/Rufus:
   - DD mode; GPT/UEFI; “List USB Hard Drives” if needed; real ISO file, not a
     symlink.

## Task 6 — documentation

- `docs/install.md`: automatic path; state the root prompt, the user password
  receipt, the first-boot service, and the firmware setup-mode requirement.
- `README.md`: first-install section; remove the v1 claim that the automatic
  installer sets both passwords pre-boot.
- `plan/README.md`: index this plan and the session note.
- Keep the manual recovery path in `docs/install.md`.

## Acceptance criteria

- `nix build .#installerIso` succeeds from a staged tree.
- The installer completes with only: disk confirmation, receipt acknowledgement,
  root password prompt, and optional token.
- The installed system reaches SDDM; `user` logs in with the receipt password;
  `root` logs in at the console with the prompt password.
- `/var/lib/sunflake/initial-passwords` is removed after first boot.
- Lanzaboote reaches `Secure Boot: enabled (user)` after the auto-enroll reboot
  (OVMF test).
- `sunflake-secureboot` enrolls PCR 7 and the system boots without a root LUKS
  prompt after enrollment.
- `nix flake check`, `nix fmt -- --ci`, and shellcheck pass.
- Docs match the implementation.

## Risks and traps

- `openssl passwd -6` must produce a hash `chpasswd -e` accepts; test in the
  target chroot/VM.
- The firstboot service must run after the user is created and before SDDM;
  verify ordering in the built unit.
- `users.mutableUsers = true` must not be overridden elsewhere.
- `nixos-install`’s root prompt depends on the target’s `passwd`; if it fails,
  stop and inspect rather than rebooting.
- Disko plain-file mode ignores `imports`; do not reintroduce the wrapper bug.
- `--yes-wipe-all-disks` is required; do not remove it.
- `SYSTEM` empty must abort; never call `nixos-install --system ""`.
- `installerIso` must stay a top-level flake output.
- The ISO embeds the tracked tree; `git add -A` before building.
- The firmware “Setup Mode: Disabled” label can lie while PK is empty; verify
  with `bootctl`.
- The old `sbctl` key archive lives on the old root, not the USB; copy it before
  disko if it is still wanted. The new install generates a new key set.
- The v1 USB’s automatic installer is broken; do not use it for the final
  install.

## Suggested order

1. Add the firstboot module and import it in `portable`.
2. Change the installer script (hash file, remove pre-boot chpasswd, root
   prompt) and runtime inputs.
3. `git add -A`; `nix fmt -- --ci`; `nix flake check`; build the ISO.
4. QEMU/OVMF install + first-boot login test.
5. Secure Boot/TPM2 test under OVMF if possible.
6. Update docs.
7. Write the USB and reinstall the laptop.
8. After first login, back up the new `/var/lib/sbctl` encrypted and set the
   BIOS supervisor password before relying on Secure Boot.

## Tree state at hand-off (2026-10-25, after implementation)

> Superseded 2026-10-26: the Lanzaboote import was removed from `portable` and
> the machine was reinstalled from the minimal ISO with plain systemd-boot. This
> section is a snapshot of the tree at hand-off, not the current state.

- `flake.nix` has the `lanzaboote` input.
- `modules/features/secureboot/*` exists.
- `modules/installer/sunflake-install.sh` has the `recursiveUpdate` wrapper,
  `--yes-wipe-all-disks`, the root prompt (no `--no-root-passwd`), the hashed
  user-password staging, and no pre-boot `chpasswd`.
- `modules/features/firstboot` exists and is imported by `portable`.
- The built ISO/USB is the v1 image and is not usable for the automatic path;
  the v2 ISO has **not** been built.
- The changes are staged/unstaged but **not committed**.
