# Semi-autonomous installer for sunflake

> **Superseded for the password flow by
> [`sunflake-installer-v2-plan.md`](sunflake-installer-v2-plan.md).** The
> disko-wrapper and `--yes-wipe-all-disks` notes below were correct; the
> pre-first-boot `chpasswd` design was not. See
> [`sunflake-installer-session-2026-10-25.md`](sunflake-installer-session-2026-10-25.md)
> for the failure record.

A build plan. Owner: the build agent. Status: **historical; superseded** by the
minimal-ISO install path and the 2026-10-26 reinstall.

Goal: turn the manual `docs/install.md` runbook into an installer that boots,
asks a handful of front-loaded questions, and runs `disko` + `nixos-install` +
password setup + repo copy unattended. Secure Boot completes on first boot via
Lanzaboote auto-enroll; TPM2 is a one-command first-boot step.

This plan assumes the laptop is `portable` (LG Gram, `nvme0n1`). Generalising
to `tower`/`server` is a later task (they still have stub hardware configs).

## Sanity-check verdict (already verified)

- `nixos-install --no-root-passwd` (alias `--no-root-password`) exists and skips
  the root-password prompt. Verified in nixpkgs source.
- `disko` `passwordFile` is a first-class option of the LUKS device type, and
  `askPassword` defaults to false once it is set. Verified in disko source.
  The path is `...content.partitions.<name>.content.passwordFile` (the LUKS
  device is the partition's `content`).
- `disko --mode destroy,format,mount <file.nix>` accepts a plain module file, so
  a wrapper that `imports` the host `_disko.nix` and overrides the two
  `passwordFile`s works. (The runbook already invokes disko on a file.)
- `nixos-install` runs the bootloader install inside `nixos-enter`; it already
  uses `nixos-enter --root /mnt -c '...passwd'` with interactive stdin, so
  `chpasswd` in the chroot works. Use a temp file + `chpasswd < file` rather
  than a pipe to avoid any stdin ambiguity.
- `services.getty.autologinUser` exists; the minimal CD does **not** autologin
  by default, so we add it. `getty@.service` is aliased `autovt@.service`.
- `sbctl`, `xkcdpass`, `cryptsetup`, `jq`, `dialog` are all in nixpkgs.
- Lanzaboote v1.2.0's module evaluates against the pinned nixpkgs rev
  (`26f4107e…`), with `configurationLimit`, `autoGenerateKeys`,
  `autoEnrollKeys.includeFirmwareBuiltinKeys`. Verified by eval.
- `autoGenerateKeys` ⇒ `allowUnsigned` defaults true, so the first
  `nixos-install` succeeds unsigned; keys generate at first boot and
  `prepare-sb-auto-enroll` re-signs + stages, then systemd-boot enrolls next
  boot. (Lanzaboote source.)

### Still to verify on hardware / in QEMU

- The autostart mechanism (`autologinUser` + `/root/.bash_profile` seeded by an
  activation script) — confirm the live ISO reads `~/.bash_profile` for root's
  login shell and the `$(tty)` guard fires only on tty1.
- Lanzaboote auto-enroll against systemd-boot on 26.05 (OVMF QEMU test).
- LG Gram firmware setup mode. `sbctl status` / `bootctl status` on the device;
  if the firmware cannot enter setup mode, Secure Boot is off the table entirely
  and this plan's SB section is moot.

## Decisions (defaults; change if the human overrides)

1. **Secure Boot: auto-enroll, not pre-sign.** The target keeps Lanzaboote
   `autoGenerateKeys` + `autoEnrollKeys` (`autoReboot = true`). First boot
   generates/stages keys, auto-reboots, next boot enrolls. No installer-side
   signing. Pre-sign (SB on from first boot) is a stretch goal.
2. **Offline ISO is the primary medium.** The ISO carries the complete
   `portable` system closure and the pre-built home generation;
   `nixos-install --system` installs that closure without flake evaluation or
   network. The laptop's network is only needed for `rebuild home` afterward.
3. **Primary UI: line-oriented prompts**, no `dialog` dependency (works over
   serial and is simpler to test). `dialog` is an optional polish pass.
4. **Secrets: generated and printed once**, never written to disk or the Nix
   store. No `initialPassword`/`hashedPassword` in the repo (world-readable
   store).
5. **Root account:** `nixos-install --no-root-passwd` (root starts locked), then
   a generated root password via `chpasswd` for console recovery; `user` gets a
   generated password too. Both on the receipt.
6. **Vault:** TPM2 enrolls root (`nvme0n1p2`) only by default; the vault
   (`nvme0n1p3`) keeps prompting unless `sunflake-secureboot --vault` is run.

## Dependency 0 — the Secure Boot module (prerequisite)

`modules/features/secureboot/default.nix` (flake-parts module):

```nix
{ inputs, lib, ... }: {
  flake.nixosModules.secureboot = { pkgs, ... }: {
    key = "sunflake:secureboot";
    imports = [ inputs.lanzaboote.nixosModules.lanzaboote ];

    boot.loader.systemd-boot.enable = lib.mkForce false;
    boot.lanzaboote = {
      enable = true;
      pkiBundle = "/var/lib/sbctl";
      configurationLimit = 5;          # 1 GiB ESP
      autoGenerateKeys.enable = true;
      autoEnrollKeys = {
        enable = true;
        autoReboot = true;             # completes enrollment unattended
        includeMicrosoftKeys = true;
        includeFirmwareBuiltinKeys = true;   # LG firmware updates
      };
    };
    environment.systemPackages = [ pkgs.sbctl ];
  };
}
```

Plus:

- `flake.nix`: add `lanzaboote` input (`github:nix-community/lanzaboote/v1.2.0`,
  `inputs.nixpkgs.follows = "nixpkgs"`). It is public, so `nixos-install` fetches
  it over the network — no ISO payload change needed.
- `modules/hosts/portable/default.nix`: add `self.nixosModules.secureboot`.
- Leave `modules/system/boot/default.nix` alone (its `systemd-boot.enable =
  true` is `mkForce`d off by the module above; `tower`/`server` keep
  systemd-boot).

## Workstream 1 — installer script

New file `modules/installer/sunflake-install.sh`, packaged as
`pkgs.writeShellApplication { name = "sunflake-install"; }` (must be
shellcheck-clean). Flow:

1. **Sanity preflight.** Refuse if `/iso/sunflake` is missing, if not UEFI
   (`/sys/firmware/efi` absent), or if a marker `/run/sunflake/started` exists.
2. **Disk selection.** List `lsblk -dno NAME,SIZE,MODEL,SERIAL,TRAN`; exclude
   `TRAN=usb` and the disk that carries the `sunflake-installer` label
   (`blkid -L sunflake-installer` → parent via `lsblk -no PKNAME`). Require the
   operator to type the device name (or use `SUNFLAKE_DISK` / `--disk` for
   QEMU). If more than one internal disk, warn and require an explicit choice.
   This is the destructive gate — never auto-select.
3. **No network step.** The ISO carries the target closure, so the install is
   offline. The first `rebuild home` is the first thing that uses the network.
4. **Setup-mode check.** Read the efivar:
   `od -An -tu1 -j4 -N1 /sys/firmware/efi/efivars/SetupMode-* 2>/dev/null`.
   If `1`, note "Secure Boot will enroll on first boot"; if not, print the
   firmware instruction (Security → Secure Boot Configuration → reset to setup
   mode) and continue — enrollment can be deferred.
5. **Secrets.** Generate four values with `xkcdpass -n 6 -d '-'` (LUKS root,
   LUKS vault) and `xkcdpass -n 5 -d '-'` (account user, account root). Print a
   receipt to the console and require a typed confirmation ("type `recorded`")
   before any destructive step.
6. **disko.** Write the two passphrases to `/run/sunflake/{root,vault}.pass`
   (umask 077), emit a wrapper and run it:

   ```sh
   cat > /run/sunflake/disk.nix <<EOF
   { lib, ... }: {
     imports = [ /iso/sunflake/modules/hosts/portable/_disko.nix ];
     disko.devices.disk.main.device = lib.mkForce "/dev/$disk";
     disko.devices.disk.main.content.partitions.cryptroot.content.passwordFile = "/run/sunflake/root.pass";
     disko.devices.disk.main.content.partitions.vault.content.passwordFile = "/run/sunflake/vault.pass";
   }
   EOF
   disko --mode destroy,format,mount /run/sunflake/disk.nix
   ```

7. **Install.** `nixos-install --root /mnt --no-root-passwd --no-channel-copy
   --system "$SYSTEM"`, where `$SYSTEM` is discovered from
   `/nix/store/*-nixos-system-portable-*` (the ISO carries it). No flake, no
   network, no `--override-input`.
8. **Accounts.** Set passwords via a temp file (no stdin guessing):

   ```sh
   mkdir -p /mnt/tmp
   printf 'user:%s\nroot:%s\n' "$user_pass" "$root_pass" > /mnt/tmp/sunflake-passwords
   nixos-enter --root /mnt -c '/nix/var/nix/profiles/system/sw/bin/chpasswd < /tmp/sunflake-passwords'
   rm -f /mnt/tmp/sunflake-passwords
   ```

   Then copy the pre-built home generation so `rebuild home` does not compile
   Caelestia:

   ```sh
   nix copy --no-check-sigs --to "local?root=/mnt" "$HOME_GEN"
   ```

9. **Repo copy + token.**

   ```sh
   install -d -o 1001 -g 100 /mnt/home/user/Projects
   cp -a /iso/sunflake /mnt/home/user/Projects/sunflake
   chmod -R u+w /mnt/home/user/Projects/sunflake
   chown -R 1001:100 /mnt/home/user/Projects/sunflake
   ```

   If a GitHub token was supplied (hidden `read -s`):

   ```sh
   install -d -m 700 -o 1001 -g 100 /mnt/home/user/.config/nix
   printf 'access-tokens = github.com=%s\n' "$token" > /mnt/home/user/.config/nix/nix.conf
   chown 1001:100 /mnt/home/user/.config/nix/nix.conf
   chmod 600 /mnt/home/user/.config/nix/nix.conf
   ```

10. **Wrap up.** Print the first-boot steps (remove USB; `sunflake-secureboot`;
    `rebuild home`; LUKS header backups), offer
    `poweroff` or a shell.

## Workstream 2 — ISO wiring

In `modules/installer/default.nix`:

```nix
services.getty.autologinUser = lib.mkForce "root"; # installation-device sets "nixos"

system.activationScripts.sunflakeInstaller = ''
  install -d -m 700 /root
  cat > /root/.bash_profile <<'PROFILE'
  if [ "$(tty)" = "/dev/tty1" ] && [ -d /iso/sunflake ] && [ ! -e /run/sunflake/started ]; then
    exec /run/current-system/sw/bin/sunflake-install
  fi
  PROFILE
'';

isoImage.storeContents = [
  config.system.build.toplevel
  portableSystem   # self.nixosConfigurations.portable...toplevel
  portableHome     # self.homeConfigurations."user@portable".activationPackage
];

environment.systemPackages = [
  inputs.disko.packages.${system}.disko
  pkgs.vim pkgs.nano
  sunflakeInstall
];
```

`sunflakeInstall` is the `writeShellApplication` from Workstream 1. It must
**not** embed `portableSystem`/`portableHome` in its text: that makes
`portable` (which references `self.packages.rebuild`) force the installer,
which references `portable` — infinite recursion. The script discovers the
paths from `/nix/store/*-nixos-system-portable-*` and
`/nix/store/*-home-manager-generation` instead.

The ISO is exposed as a **top-level** `flake.installerIso`, not
`perSystem.packages.installerIso`, for the same recursion reason. `nix build
.#installerIso` still resolves it.

tty2+ stay as normal getty (escape hatch). Verify the `.bash_profile` actually
runs: if root's login shell on the CD does not source it, fall back to a
systemd service with `TTYPath=/dev/tty1` and disable `getty@tty1`.

## Workstream 3 — first-boot `sunflake-secureboot`

Add a target script (in the secureboot feature module, or a `rebuild`-style
feature) that the installer's receipt references:

```sh
#!/usr/bin/env bash
set -euo pipefail
root=${1:-/dev/nvme0n1p2}
vault=${2:-/dev/nvme0n1p3}
bootctl status | grep -q 'Secure Boot: enabled (user)' || {
  echo "Secure Boot is not in user mode yet; enroll first."; exit 1; }
systemd-cryptenroll --tpm2-device=auto --tpm2-pcrs=7 "$root"
sbctl verify
cryptsetup luksDump "$root" | grep -A5 Tokens
```

`systemd-cryptenroll` prompts once for the existing passphrase. Add
`--tpm2-with-pin=yes` if a PIN is wanted (then it prompts for the PIN too).
`--vault` (or an explicit `$vault` arg) enrolls the vault; default is to leave
it prompting. Re-enroll after firmware/dbx changes with `--wipe-slot=tpm2`.

## Workstream 4 — docs

- `docs/install.md`: add an "Automatic install" section at the top (boot →
  answer the prompts → done), keep the manual path beneath it. Record the
  Secure Boot first-boot behavior and the recovery sequence (disable SB to
  unboot the unsigned state, `sbctl enroll-keys` if setup mode was missed).
- `README.md`: adjust the "Secure Boot off during install" wording so it reads
  as "off to boot the ISO, auto-enrolls on first boot".
- The `sunflake-install` riglet in `~/projects/ricebuddy` (riglets/docs/
  sunflake-install/SKILL.md): reflect the new flow.

## Workstream 5 — tests (before the laptop)

1. `shellcheck modules/installer/sunflake-install.sh`; `nix fmt -- --ci`;
   `nix flake check`; `nix build .#installerIso`.
2. QEMU/OVMF, NVMe-backed disk, `SUNFLAKE_DISK=/dev/nvme0n1` (or config USB):
   boot the ISO, run the installer headless, confirm disko + `nixos-install` +
   account passwords + repo copy complete and the machine first-boots.
3. Secure Boot auto-enroll under OVMF with custom keys (stretch; proves the
   generate/stage/enroll sequence before the LG Gram).
4. `sunflake-secureboot` in the VM: verify TPM2 enroll + `sbctl verify`.

## Traps (in addition to the repo's existing list)

- The ISO embeds the **tracked** tree: commit (or `git add -A`) before
  `nix build .#installerIso`, or the script is silently absent from
  `/iso/sunflake`.
- `nixos-install` needs network for the public inputs (nixpkgs, lanzaboote,
  disko, home-manager). An offline ISO is a stretch (below), not v1.
- Do not put secrets in the store. `initialPassword`/`hashedPassword` write
  into the world-readable closure; use `chpasswd` at install time.
- `/run` and `/root` on the live ISO are tmpfs: passphrases and the receipt
  vanish on poweroff by design. Do not persist them to `/mnt`.
- The target's `user` is uid 1001, group `users` is gid 100; the token and repo
  copy must be owned accordingly or the first login breaks.
- `disko` is destructive; the disk gate (typed device name) is mandatory and the
  USB must be excluded by label.
- `autoReboot = true` will reboot the machine during first boot; the receipt
  must be recorded at install time, not first boot.

## Stretch (not v1)

- **Pre-sign mode:** bind-mount `/mnt/var/lib/sbctl` → `/var/lib/sbctl`,
  `sbctl create-keys`, `nixos-install` signs, `sbctl enroll-keys --microsoft
  --firmware-builtin`, reboot with SB on from first boot. Needs a host variant
  without `autoEnrollKeys`. More moving parts; only after Workstream 5.2/5.3.
- **Config USB zero-prompt mode:** a `sunflake-install.json` (disk serial,
  passphrases, passwords, token) read from a labeled second USB; validate the
  serial, skip prompts, poweroff. Secrets live on the USB.
- **`dialog` TUI** over the line-oriented prompts.

The **offline ISO is implemented, not a stretch**: the ISO carries the target
closure and home generation, and the installer uses `nixos-install --system`.

## Definition of done

- `nix build .#installerIso` carries the installer; the QEMU install completes
  disko, `nixos-install`, account passwords, repo copy and token with zero
  further input after the initial prompts.
- First boot reaches SDDM; Secure Boot reaches `enabled (user)` after the
  auto-enroll reboot (OVMF), `sbctl verify` is clean.
- `sunflake-secureboot` enrolls PCR 7 and the root unlocks via TPM on the next
  boot.
- `docs/install.md`, `README.md` and the `sunflake-install` riglet match the
  implementation.

## Open questions for the human

1. `autoReboot = true` (unattended, two boots) or `false` (one manual reboot)?
2. Vault: keep prompting, or TPM2-enroll too?
3. Root account: generated password printed, or leave locked and rely on `sudo`?

Answered 2026-10-24: the firmware is in setup mode (Lanzaboote can enroll) and
the laptop has network; the offline ISO is requested and is the primary medium.
