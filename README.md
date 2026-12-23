# sunflake-installer

The install medium for [sunflake](https://github.com/ineptalchemist/sunflake):
a minimal NixOS live ISO carrying the sunflake tree, the rig sources and
`sunflake-install` — a Go program with two layers, a terminal UI and a
prompt-free engine (`sunflake-install run --answers …`).

The install is a normal `nixos-install --flake`, built from the sources on the
stick, so it needs a network. It also builds the host's base desktop Home
Manager generation (`homeConfigurations."user@<host>-desktop"`) into the target
store and stages it for the first-boot `sunflake-firstboot-home` service, so
the first login gets Hyprland + Caelestia and its everyday utilities with no
network or `rebuild home`. The full profile (`user@<host>`), with the browser,
editors, office/media apps and agent stack, stays for a later `rebuild home`.
The design is `plan/sunflake-installer-v4-plan.md`, building on
`plan/sunflake-installer-v3-plan.md`.

## Build

```
nix build .#installerIso
sudo dd if=result/iso/*.iso of=/dev/sdX bs=4M status=progress conv=fsync
```

Boot it and the installer starts by itself on tty1; Ctrl-C leaves a root shell
on the same tty, and Ctrl-Alt-F2 opens another for `nmcli` or a look around.

## Outputs

| Output | What it is |
| --- | --- |
| `installerIso` | the install medium (live system, tty1 autostart, volume ID `sunflake-installer`) |
| `installerSshIso` | the same ISO plus sshd on port 2222 with the two throwaway debug keys |
| `nixosConfigurations.installer` | the live system `installerIso` is built from |
| `nixosConfigurations.installer-ssh` | the live system `installerSshIso` is built from |
| `packages.x86_64-linux.sunflake-install` | the Go installer program (its check runs `go test`) |
| `packages.x86_64-linux.sunflake-hwlab` | the guarded hardware runner for the LUKS lab (not on the ISO) |
| `devShells.x86_64-linux.installer` | Go + gopls for working on `src/` |
| `checks.x86_64-linux.installer` | the host-contract check: wrapper shape, LUKS table, first-boot wiring |
| `checks.x86_64-linux.luks-contract` | the LUKS boot contract (`plan/sunflake-installer-luks-acceptance.md`): one stage-1 prompt per boot-critical device, vault `noauto`, `/data` not mounted at boot |
| `checks.x86_64-linux.go-fmt`, `.go-vet` | `gofmt -l` and `go vet ./...` over `src/` |
| `checks.x86_64-linux.sunflake-hwlab` | the lab runner's tests: allowlist, approval refusal, serial parsing, locking, the secret scan |
| `installerTests.{smoke,luks,e2ePlain}` | VM tests of the built ISO (`nix build .#installerTests.smoke`; `luks` is the serial-first encrypted-install lane) |

## What is on the ISO

The payload of the volume mounted at `/iso`:

- `/iso/sunflake` — the locked sunflake tree (`inputs.sunflake.outPath`)
- `/iso/installer/disko-wrapper.nix` — this repo's wrapper for disko's
  plain-file mode
- `/iso/repos/<name>` — the locked source of each rig input
  (buddybox, ricebuddy, codebuddy, notebuddy, rootbuddy), so the installer can
  override the private inputs by path and needs no token

## The contract with sunflake

Everything host-side comes through one data contract:

```nix
inputs.sunflake.installer = {
  hosts;   # the installable-host table: diskoConfig, hardwareConfig,
           # generateHardwareConfig, luksDevices, passwords, desktopHome,
           # mountPoints, partitionLabels
  repos;   # [{ name; source; }] — the rig sources, one per locked input
};
```

`desktopHome` explicitly names the base desktop home configuration the
installer prebuilds (`user@<host>-desktop`), separate from the full
`user@<host>` profile. `partitionLabels` lists the host's explicit GPT
partition labels; the installer refuses to install when another attached disk
already carries one of them, because `/dev/disk/by-partlabel` is global. The
hosts JSON the engine reads is built from those two:
`{"privateInputs":[names...],"hosts":{...}}`. Its schema is fixed — the Go
code in `src/internal/hosts/` reads and validates it, and
`nix/checks/host-contract.nix` guards the wrapper and the table against it,
including each host's `homeConfigurations."user@<host>-desktop"` and the
`sunflake-firstboot-home` service that activates the prebuilt generation.
The disko and hardware files stay in sunflake; they are read from the locked
tree (`${inputs.sunflake}/${host.diskoConfig}`), never from a sibling checkout.

## Repository layout

- `src/` — the Go module (`sunflake/installer`): engine (`internal/engine`),
  host table (`internal/hosts`), TUI (`internal/tui`), the hardware lab
  runner (`internal/hwlab`, `cmd/sunflake-hwlab`) and the small companions
  (`answers`, `lsblk`, `theme`).
- `nix/` — `iso.nix` (the live systems and ISOs), `package.nix`
  (`sunflake-install`), `hwlab-package.nix` (`sunflake-hwlab`),
  `disko-wrapper.nix` (disko's plain-file wrapper),
  `checks/host-contract.nix`, `checks/luks-contract.nix` (with its facts in
  `checks/luks-contract-facts.nix` and negative tests in
  `checks/luks-contract-selftest.sh`), `checks/go.nix`, `tests/vm.nix`.
- `bin/sunflake-ask.sh` — the break-glass agent over curl and jq; no endpoint,
  no key: those are given on the machine.
- `docs/hwlab-runbook.md` — the hardware runner's operator runbook, and
  `docs/hwlab-dry-run.txt` its captured dry-run transcript.
- `plan/` — the installer design notes, copied from sunflake.
- `.github/workflows/ci.yml` — format, `nix flake check -L`, the ISO build,
  and the VM smoke test.

## Verifying

```
git add -A              # a flake in a git tree is read as the tracked tree
nix fmt -- --ci
nix flake check -L      # host contract + go test/gofmt/vet
nix build .#installerIso
nix build -L .#installerTests.smoke   # needs KVM
```

`luks` and `e2ePlain` need a network outside the build sandbox:
`nix build -L .#installerTests.luks --option sandbox false` or
`nix build -L .#installerTests.e2ePlain --option sandbox false`.
