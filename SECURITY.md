# Security policy

sunflake-installer is a personal project, currently pre-1.0. Security fixes
land on `main`; there are no tagged releases yet, so no released versions are
supported separately. Once releases exist, this file will name the supported
ones.

## Reporting a vulnerability

Report privately through GitHub: open the repository's **Security** tab and
choose **Report a vulnerability**
(<https://github.com/ineptalchemist/sunflake-installer/security/advisories/new>).
That opens a thread only you and the maintainer can see. Please do not open a
public issue for a security problem.

Include what you found, where (file, host or module), how to reproduce it, and
what an attacker could do with it.

This is a single-maintainer project with no security team or service-level
promise: reports are acknowledged as soon as possible, and fixes go to `main`
once verified. Please allow time for a fix before disclosing publicly; credit
is given on request.

## Scope

In scope: the installer engine and TUI (`src/`), the live ISO recipe and the
debug ssh variant (`nix/iso.nix`), the disko wrapper (`nix/disko-wrapper.nix`),
the host-contract checks and VM tests, and the policies they encode (secret
handling, device-path validation, mount-point handling). A problem that lives
in the hosts or the host table belongs to
[sunflake](https://github.com/ineptalchemist/sunflake) — report it there.

Out of scope: vulnerabilities in NixOS, nixpkgs packages, flake inputs, disko
or the installed hosts' configuration — report those upstream (for NixOS, the
security tracker at <https://tracker.security.nixos.org/>). Deliberate,
documented choices are not vulnerabilities — for example, `installerSshIso`
carrying a public debug key that grants root on anything it boots: that is
what the output exists for, and the default `installerIso` carries no ssh
server and no key at all.

## What the installer does with secrets

The engine never puts a LUKS passphrase or an account password in argv, the
environment, the log or the dry-run: they are written to 0600 files under
`/run/sunflake` (a tmpfs) or piped to a process on stdin. The VM tests' LUKS
passphrases and passwords (`nix/tests/vm.nix`) are throwaway fixtures for a
blank virtual disk.

The hardware lab runner (`sunflake-hwlab`, `docs/hwlab-runbook.md`) follows
the same rule: passphrases live only in throwaway 0600 state under its state
directory (never argv, environment, a log or this repository), and every
artifact it keeps or mirrors to the results disk is scanned first for
passphrases, key material, cryptsetup header dumps and the LUKS header magic.
A hit refuses the artifact instead of saving it.

No telemetry. No plaintext secrets are committed; keys and tokens stay outside
Git.
