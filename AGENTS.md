# sunflake-installer

The installer for the sunflake NixOS configuration: the Go engine/TUI
(`src/`), the live ISO recipe (`nix/iso.nix`), the host-contract checks
(`nix/checks/`), the VM tests (`nix/tests/`) and the CI. This is a plain flake
— no flake-parts, no import-tree.

## Ownership

- **This repo owns the installer.** The engine and TUI, the ISO recipe, the
  disko wrapper, the VM tests and the CI. Host changes are never made here.
- **sunflake owns the hosts.** The installable-host table, each host's
  `_disko.nix` and `_hardware-configuration.nix`, and the first-boot password
  module live in sunflake and reach this repo through one data contract:
  `inputs.sunflake.installer = { hosts; repos; }`. A host change is made in
  sunflake, and this repo picks it up with `nix flake update sunflake` (the
  flake locks `github:ineptalchemist/sunflake`; the lock must land on a
  sunflake `main` commit that exports the contract). If a host lands with a
  shape the installer does not understand, `nix/checks/host-contract.nix`
  fails — fix it there or in sunflake, do not paper over it here.
- **Sibling-repo boundary.** The five rig inputs (buddybox, ricebuddy,
  codebuddy, notebuddy, rootbuddy) are owned by their own repos; sunflake
  locks them and passes their sources as `installer.repos`, staged at
  `/iso/repos/<name>`. Do not vendor a rig's code here, and do not fetch a
  rig from its own repo at install time — the path override is what keeps a
  token off the installer.
- **Cross-repo changes are separate reviews.** If a change needs sunflake and
  this repo (say a new host or a contract extension), land the sunflake side
  first, `nix flake update sunflake` here, and test them as two changes.

## Traps that do not error

- **A flake in a git working tree is read as the tracked tree**, so an
  unstaged file is invisible: `nix eval` and rebuilds quietly use the old
  tree. `git add` first, then evaluate — this also applies to the ISO build,
  whose payload is `inputs.sunflake.outPath` and this repo's tracked tree.
- **The engine's paths are fixed.** `/iso/sunflake` (the sunflake tree),
  `/iso/installer/disko-wrapper.nix` (the wrapper), `/iso/repos` (the rig
  sources) and the label link `/dev/disk/by-label/sunflake-installer` are set
  in `src/internal/engine/engine.go` (`DefaultPaths`) and must match
  `nix/iso.nix`. The hosts JSON schema
  (`{"privateInputs":[names...],"hosts":{...}}`) is fixed too:
  `src/internal/hosts/` is the reader, `nix/iso.nix` the writer, and both
  sides have checks.
- **The disko wrapper must not use the module system.** disko's plain-file
  mode does `import <file>` and reads `disko.devices`; a wrapper built from
  `imports` or `lib.mkForce` is silently ignored — that is how the v1
  installer failed, after partitioning had started.
  `nix/checks/host-contract.nix` imports the wrapper the same way disko does
  for every host.
- **`installerTests` is a top-level output, not `checks`**, so
  `nix flake check` does not follow it: the VM tests need KVM, and `luks` /
  `e2ePlain` need a network outside the sandbox.

## Ground rules

- **Verification.** `git add -A` first, then:
  - `nix fmt -- --ci`
  - `nix flake check -L` (host contract, `go test` via the package check,
    gofmt, go vet)
  - `nix build .#installerIso`
  - `nix build -L .#installerTests.smoke` (needs KVM; the CI smoke job runs it)
  Go changes can be iterated with `cd src && go test ./...`.
- **No plaintext secrets in this repository.** It is public, so it must never
  contain secrets. The LUKS passphrases and account passwords of the VM tests
  (`nix/tests/vm.nix`) are throwaway test fixtures — never real ones. The
  debug keys on `installerSshIso` are public on purpose, but they grant root
  on anything that boots that ISO; do not add anything with more reach.

## Where things are

- `README.md` — the human view: outputs, ISO payload, the contract, layout.
- `nix/iso.nix` — `nixosConfigurations.installer` / `.installer-ssh` and the
  top-level `installerIso` / `installerSshIso` outputs (top-level, not under
  `packages`: that would force the installer while a host is evaluated).
- `nix/package.nix` — the `sunflake-install` package; `buildGoModule` runs
  `go test` as its check.
- `nix/checks/host-contract.nix` — wrapper shape, LUKS table and first-boot
  wiring for every host the locked sunflake offers.
- `nix/tests/vm.nix` — `installerTests.{smoke,luks,e2ePlain}`: boot the built
  ISO, drive the engine, read the serial console. `luks` is the serial-first
  encrypted-install acceptance lane; its design is
  `plan/sunflake-installer-serial-luks-lane.md`.
- `plan/` — the installer design notes (v2–v4 and supporting notes), copied from sunflake.