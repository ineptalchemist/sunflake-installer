# Negative tests for nix/checks/luks-contract.nix.
#
# The check passes on the locked inputs today, which proves nothing about
# whether it can fail. This script evaluates luks-contract-facts.nix against
# the same real host table and configurations with one fact broken at a time,
# and asserts that the expected problem appears. Run from the repository root:
#
#   bash nix/checks/luks-contract-selftest.sh
#
# It evaluates the flake (impure: builtins.getFlake on ./. ) but builds nothing.
set -eu

root=$(cd "$(dirname "$0")/../.." && pwd)

# Evaluate the facts with `edit` applied. `edit` sees { hosts; configOf; } and
# returns { hosts; configs; }, where configs overrides the evaluated
# configuration of the named hosts only (each host is evaluated once).
# stderr is kept apart so a Nix warning is not mistaken for a problem line.
eval_facts() {
  err=$(mktemp)
  if ! out=$(nix eval --impure --no-warn-dirty --raw --expr "
    let
      f = builtins.getFlake (toString $root);
      sunflake = f.inputs.sunflake;
      hosts = sunflake.installer.hosts;
      configOf = n: sunflake.nixosConfigurations.\${n}.config;
      # Deep enough for these tests: an update at each level along a path.
      under = path: value: set:
        if path == [ ] then value
        else set // {
          \${builtins.head path} = under (builtins.tail path) value
            (set.\${builtins.head path} or { });
        };
      patched = ($1) { inherit hosts configOf under; };
      overrides = patched.configs or { };
      fake = sunflake // {
        installer = sunflake.installer // { hosts = patched.hosts; };
        nixosConfigurations = sunflake.nixosConfigurations // builtins.mapAttrs
          (n: edit: sunflake.nixosConfigurations.\${n} // { config = edit (configOf n); })
          overrides;
      };
      inputs = { inherit (f.inputs) nixpkgs; sunflake = fake; };
    in
    builtins.concatStringsSep \"\n\" (import $root/nix/checks/luks-contract-facts.nix { inherit inputs; }).problems
  " 2>"$err"); then
    cat "$err" >&2
    rm -f "$err"
    return 1
  fi
  rm -f "$err"
  printf '%s' "$out"
}

# One drift per case: NAME, the Nix edit, and the error fragment that must
# appear. The edits touch only the named facts (via `under`), so everything
# else stays exactly as locked.
run_case() {
  name=$1
  edit=$2
  want=$3

  out=$(eval_facts "$edit") || {
    echo "FAIL $name: the facts did not evaluate" >&2
    return 1
  }

  if ! printf '%s\n' "$out" | grep -qF -- "$want"; then
    echo "FAIL $name: the expected problem did not appear" >&2
    echo "  wanted: $want" >&2
    printf '%s\n' "$out" | sed 's/^/  got: /' >&2
    return 1
  fi
  echo "ok   $name"
}

# The base case: nothing edited, no problems.
base=$(eval_facts '{ hosts, ... }: { inherit hosts; }') || exit 1
if [ -n "$base" ]; then
  echo "FAIL no drift: the facts already report problems" >&2
  printf '%s\n' "$base" | sed 's/^/  got: /' >&2
  exit 1
fi
echo "ok   no drift: no problems"

# The installer collects one passphrase fewer than the layout has headers.
run_case \
  "install: a missing passphrase" \
  '{ hosts, ... }: {
    hosts = hosts // { tower-amd = hosts.tower-amd // { luksDevices = [ "cryptroot" ]; }; };
  }' \
  "tower-amd: the installer collects passphrases for [cryptroot], but the installed system's LUKS devices are [cryptroot vault]"

# The vault starts prompting in stage 1 again (the pre-fix behavior).
run_case \
  "boot: the vault prompts in stage 1" \
  '{ hosts, under, ... }: {
    inherit hosts;
    configs.tower-amd = c: under [ "boot" "initrd" "luks" "devices" "vault" "crypttabExtraOpts" ] [ ] c;
  }' \
  "tower-amd: stage 1 asks for 'vault' at boot although no filesystem mounted at boot uses it"

# /data loses noauto: it would be mounted at boot and pull the vault in.
run_case \
  "vault-on-demand: /data mounts at boot" \
  '{ hosts, under, ... }: {
    inherit hosts;
    configs.tower-amd = c: under [ "fileSystems" "/data" "options" ] [ "compress=zstd" "noatime" ] c;
  }' \
  "tower-amd: /data mounts at boot"

# /data points at the root pool instead of the vault: the vault passphrase
# would not open it.
run_case \
  "vault-on-demand: /data is not the vault" \
  '{ hosts, under, ... }: {
    inherit hosts;
    configs.tower-amd = c: under [ "fileSystems" "/data" "device" ] "/dev/mapper/cryptroot" c;
  }' \
  "tower-amd: /data is backed by /dev/mapper/cryptroot, not /dev/mapper/vault"

# A wrong passphrase gets only one try, so the retry cannot happen.
run_case \
  "retry: tries=1 on cryptroot" \
  '{ hosts, under, ... }: {
    inherit hosts;
    configs.tower-amd = c: under [ "boot" "initrd" "luks" "devices" "cryptroot" "crypttabExtraOpts" ] [ "tries=1" ] c;
  }' \
  "tower-amd: 'cryptroot' sets tries=1"

# A unit that pulls the vault in at boot (a data.mount dependency).
run_case \
  "boot: a unit pulls the vault in" \
  '{ hosts, under, ... }: {
    inherit hosts;
    configs.tower-amd = c: under [ "systemd" "units" "btrfs-scrub-data.service" "unitConfig" "RequiresMountsFor" ] [ "/data" ] c;
  }' \
  "tower-amd: unit btrfs-scrub-data.service references data.mount or the vault's cryptsetup unit"

# The unencrypted host grows a /data mount point the install would have to
# mount but the installed system does not declare.
run_case \
  "regression: tower-amd-plain gains /mnt/data" \
  '{ hosts, ... }: {
    hosts = hosts // {
      tower-amd-plain = hosts.tower-amd-plain // {
        mountPoints = hosts.tower-amd-plain.mountPoints ++ [ "/mnt/data" ];
      };
    };
  }' \
  "tower-amd-plain: the disko layout declares /mnt/data, but the installed system has no /data filesystem"

echo "luks-contract-selftest: all cases behaved as expected"
