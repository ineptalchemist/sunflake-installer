# LUKS acceptance contract

Status: **accepted 2026-12-21.** What an encrypted install must do, what the
installer repository checks statically today, and what only a VM or hardware
run can prove. Every fact below was read from the locked inputs of this
repository (`inputs.sunflake`, locked at sunflake `8321b5b`), not assumed.

## The contract

For a host with a vault (`tower-amd`, `tower-nvidia`; `tower-amd-plain` has
none):

| # | Promise | Source of truth |
| --- | --- | --- |
| 1 | **Install collects both passphrases.** The answers file carries one passphrase per LUKS header in the layout, `cryptroot` and `vault`, because disko formats both. | host table `luksDevices` = `_disko.nix` LUKS names |
| 2 | **Boot asks for cryptroot only.** Stage 1 unlocks the root pool and nothing else. | `boot.initrd.luks.devices.vault.crypttabExtraOpts` contains `noauto` |
| 3 | **The vault never comes up by itself.** No unit at boot pulls in `systemd-cryptsetup@vault.service`. | no unit references `data.mount` or the vault unit |
| 4 | **`/data` is not mounted at boot.** It is a `noauto` fstab entry, not `neededForBoot`, backed by `/dev/mapper/vault`. | `fileSystems."/data"` |
| 5 | **The vault unlocks on demand, with its own passphrase, and mounts at `/data`.** | documented below; exercised by the VM lane (`t_ada30ffd`) |
| 6 | **It closes again.** Unmount, then stop the unit. | documented below |
| 7 | **A wrong passphrase can be retried.** `tries` is not 1, so a mistyped cryptroot passphrase asks again instead of failing the boot. | `crypttabExtraOpts` of `cryptroot` |
| 8 | **The same holds after a reboot.** Nothing is one-shot. | rows 2-7 are static config, not runtime state |
| 9 | **`tower-amd-plain` is unaffected.** No LUKS, no crypttab, no `/data`. | its host table entry and configuration |

## How to unlock and close the vault

Sunflake documents this sequence (`modules/system/storage`):

```sh
sudo systemctl start systemd-cryptsetup@vault.service   # asks for the vault passphrase
sudo mount /data
...
sudo umount /data
sudo systemctl stop systemd-cryptsetup@vault.service
```

The `noauto` vault entry lives in **stage 1's** crypttab; the installed
system has no stage-2 `/etc/crypttab` (verified: `environment.etc` has no
`crypttab`). Whether `systemd-cryptsetup@vault.service` therefore exists as
an instantiable unit after boot, and whether the sequence above really works
at runtime, must be verified by the VM lane (`t_ada30ffd`). If the unit is
not there in stage 2, the documented command is a sunflake follow-up (a
stage-2 crypttab entry, or `cryptsetup open /dev/disk/by-partlabel/... vault`
instead) -- not something this repository can change.

## Acceptance matrix

Legend: **static** = checked by `nix/checks/luks-contract.nix` in this repo
(`nix build .#checks.x86_64-linux.luks-contract`); **VM** = needs the serial
VM lane; **hardware** = the guarded runner (`t_e3225f2a`), human-gated.

| Scenario | What must be observed | Static | VM | Hardware |
| --- | --- | --- | --- | --- |
| Install, encrypted | Both passphrases collected; disko formats both headers; `/mnt/data` mounted during install | yes | yes | yes |
| First boot | One prompt (`cryptroot`); multi-user reached with the right passphrase | yes | yes | yes |
| Wrong, then right | Wrong cryptroot passphrase is refused and asked again; the right one boots | partially (`tries` > 1, i.e. not one attempt) | yes | yes |
| Vault on demand | `/data` absent after boot; `systemctl start systemd-cryptsetup@vault.service` + `mount /data` works with the vault passphrase | partially (vault `noauto`, `/data` noauto, `/data` on the vault, nothing pulls it in) | yes | yes |
| Vault closed | `umount /data` + `systemctl stop ...` deactivates it; `/data` empty again | partially (no unit keeps it busy) | yes | yes |
| Reboot | Same single prompt, same vault behavior | yes | yes | yes |
| `tower-amd-plain` | No LUKS prompt, no `/data`, login works | yes | yes (`e2ePlain`) | - |

What static checks cannot prove, and the VM lane must: that the **right**
passphrase is actually accepted, that a wrong one is retried interactively,
that stage 1 asks once at a real console, and that the runtime unlock/mount/
close sequence works on a real filesystem. No static check can substitute for
those.

## Verified facts (locked sunflake `8321b5b`, 2026-12-21)

> Historical snapshot: the partition labels below (`disk-main-*`) were replaced
> on 2026-12-23 by per-host labels (`sunflake-<host>-cryptroot` / `-vault`).
> See `docs/partitioning.md` in sunflake for the current layout.

- `boot.initrd.luks.devices`: `cryptroot` (no `noauto`), `vault`
  (`crypttabExtraOpts = [ "noauto" ]`), systemd stage 1.
- Stage 1 crypttab (`initrd-crypttab`), exactly:
  `cryptroot /dev/disk/by-partlabel/disk-main-cryptroot - discard`
  `vault /dev/disk/by-partlabel/disk-main-vault - noauto`
- `/data`: `/dev/mapper/vault`, btrfs, `compress=zstd,noatime,noauto`,
  `neededForBoot = false`. There is no stage-2 `/etc/crypttab`; the vault
  unit lives in the stage-1 crypttab only.
- No systemd unit in the evaluated configuration references `data.mount` or
  `systemd-cryptsetup@vault.service`.
- Host table: `tower-amd` collects `[cryptroot vault]` and mounts
  `/mnt/data`; `tower-amd-plain` collects `[]` and has no `/mnt/data`.
- `systemd-cryptsetup@.service` reads `/etc/crypttab`; the default number of
  passphrase asks is 3 (`tries=` in crypttab(5), default 3, 0 = forever).
  Neither LUKS device sets `tries`, so a wrong passphrase gets further tries.

## The inconsistency this contract settles

The installer's receipt (`Receipt` in `src/internal/engine/steps.go`) says
"you will be asked for 2 LUKS passphrases", and `nix/tests/vm.nix`'s `e2e`
answers both prompts. The first is a wording bug (the install still collects
both; the boot asks one) and the second is a test that waits for a prompt
that no longer exists. The storage policy is right: the vault is `noauto`.
The fix is on the installer side, in `t_dbfb440c` (receipt and docs) and
`t_ada30ffd` (the VM lane). The sunflake documents still say the vault "asks
again on every boot" (`docs/install.md`), which is a sunflake-side follow-up.

## Follow-up cards

| Where | What | Card |
| --- | --- | --- |
| sunflake-installer | Serial-first VM lane: wrong-then-right prompt, vault on demand, reboot | `t_ada30ffd` |
| sunflake-installer | Receipt and docs say two boot prompts; align with this contract | `t_dbfb440c` |
| sunflake-installer | Guarded hardware runner | `t_e3225f2a` |
| sunflake | `docs/install.md` says the vault "asks again on every boot"; `portable`'s comment says the same. Correct them to vault-on-demand. Also: there is no stage-2 crypttab, so check that `systemctl start systemd-cryptsetup@vault.service` is a real unit after boot | needs a card in the sunflake repo |

## Exact commands run

In this repository's worktree, 2026-12-21 (see the task's completion
metadata for the full transcript):

```sh
nix build .#checks.x86_64-linux.luks-contract -L
# -> luks-contract: every host matches the contract

bash nix/checks/luks-contract-selftest.sh
# -> 8 cases, all behaved as expected

nix flake check -L
# -> all checks passed! (host contract, go-fmt, go-vet, sunflake-install go test, luks-contract)

nix build .#checks.x86_64-linux.installer -L
# -> ok (existing host-contract check, unchanged)

nix build .#installerIso
# -> ok (unchanged)

nix build -L .#installerTests.smoke
# -> ok (KVM present; the VM lane for the LUKS scenarios is t_ada30ffd's)
```

The evaluated facts were read with, for example:

```sh
nix eval --impure --json --expr '
  let f = builtins.getFlake (toString ./.);
      c = f.inputs.sunflake.nixosConfigurations.tower-amd.config;
  in { luks = builtins.mapAttrs (_: v: v.crypttabExtraOpts) c.boot.initrd.luks.devices;
       data = c.fileSystems."/data".options; }'
# -> {"luks":{"cryptroot":[],"vault":["noauto"]},"data":["compress=zstd","noatime","noauto"]}
```

No destructive hardware command was run; the only disk operations were the
VM tests' disposable qcow2 image.
