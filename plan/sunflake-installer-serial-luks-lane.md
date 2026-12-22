# The serial-first LUKS VM lane

Status: **implemented 2026-12-21** (`installerTests.luks` in `nix/tests/vm.nix`).
The acceptance contract is `sunflake-installer-luks-acceptance.md` (the
contract card, `t_a7f2c669`); this note is how the VM proves it.

## Why a lane of its own

The existing `e2e` drives the installer through the TUI: it waits for the
tty1 screen with OCR, leaves it with Ctrl-C, and then starts a serial shell
by hand. Everything LUKS after that is read off the serial console anyway, so
the TUI half is only a way to get there -- and it is the fragile, slow part
(OCR on OVMF framebuffer frames). The LUKS behavior is what this lane is
about, so it removes that half instead of depending on it:

- The installer image for this lane is the same ISO build
  (`nixosConfigurations.installer`) with two kernel parameters added:
  `console=ttyS0,115200n8` (serial from the first kernel line) and
  `loglevel=7` (every message, so prompts and a wrong passphrase's refusal are
  all in the log). It is a *derived* image: the engine binary, the ISO
  payload, the host table and the disko wrapper are the installer's own,
  unchanged.
- `system.activationScripts.sunflakeInstaller` is emptied for that image: the
  TUI does not start by itself. The test runs the engine directly, from an
  answers file: `sunflake-install run --answers /tmp/answers.json`.
- No OCR, no tty switching, no keyboard into the TUI. Everything is read from
  and typed into the serial console.

This is the same trick the ISO's own "Serial console" boot entry does
(`params = [ "console=ttyS0,115200n8" ]`), applied to the whole run.

## What it proves

One test, `installerTests.luks`, in this order:

1. **Serial from the start.** The kernel log appears on the serial console
   before userspace, and a root shell is reached there.
2. **Install.** The engine installs encrypted `tower-amd` onto the blank
   virtio disk from the answers file: disko formats `cryptroot` and `vault`,
   mounts everything including `/mnt/data`, and `nixos-install` builds the
   host from the working copy.
3. **First boot, wrong then right.** The installed disk is booted (its boot
   entries get `console=ttyS0,115200n8` appended, as in `e2e`). The test types
   a wrong `cryptroot` passphrase, asserts the refusal is visible and that the
   prompt comes again, then types the right one. It asserts that no `vault`
   prompt appears.
4. **`/data` absent.** After multi-user, `/data` is not mounted and the vault
   is not open.
5. **On-demand vault.** `systemctl start systemd-cryptsetup@vault.service`,
   then `mount /data`, with the vault passphrase; a file written there is read
   back; then `umount /data` and `systemctl stop ...` close it again. If the
   unit does not exist after switch-root (the contract card found no stage-2
   `/etc/crypttab`), the test records that exact failure and fails, pointing at
   the sunflake card `t_42a2dbda`.
6. **First-boot login.** `user` logs in with the installer's password and
   `/var/lib/sunflake/initial-passwords` is gone.
7. **Reboot.** The disk boots again with the same single prompt and the same
   vault-on-demand behavior.
8. **No secrets in the log.** Every throwaway passphrase and password is
   absent from the serial log.

## Talking to prompts

The test driver reads QEMU's serial stdout line by line, so a prompt without
a trailing newline (`login: `, `Password: `, sudo's prompt, the cryptroot and
vault passphrase prompts) is invisible until something ends its line. The
lane wraps QEMU in `nix/tests/qemu-serial-relay.py`, which forwards the
serial stream unchanged and mirrors the raw bytes to
`$NIX_BUILD_TOP/serial-<machine>.raw`. Tests wait for the exact prompt in that
raw stream before typing the throwaway secret — including waiting for the
retry prompt after the wrong cryptroot passphrase — so no step depends on a
fixed pause being long enough. `sh()` still paces its typed lines slightly
and waits for an output marker.

## The two shapes of the test

`installerTests.luks` installs the real `tower-amd` closure
(`nixos-install`), so it needs the network and 8 GiB. Run it with the build
sandbox off so the VM can reach `cache.nixos.org`:

```sh
nix build -L .#installerTests.luks --option sandbox false
```

There is one LUKS lane, against the real host closure; a reduced fixture
would not prove that the installed `tower-amd` initrd and stage-2 storage
policy behave as promised.

## What the lane needs from sunflake

- **Vault unlock after switch-root** (`t_42a2dbda`): the installed system has
  no stage-2 `/etc/crypttab`, and `systemd-cryptsetup@vault.service` is
  generated from it only, so the documented
  `systemctl start systemd-cryptsetup@vault.service` may have no unit after
  boot. The lane asserts the documented command as a real action; if it
  fails, the failure belongs to that sunflake card.
- **Boot-prompt policy** (`t_9778daa1`): once the keymap / timeout / prompt
  visibility policy lands, this lane is where it is exercised: one visible
  prompt, a wrong passphrase retried rather than ending the boot, no timeout
  while typing.
