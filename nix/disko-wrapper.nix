# Plain-Nix wrapper around a host's `_disko.nix`, for the installer.
#
# disko's plain-file mode does `import <file>` and reads `disko.devices` from
# the result. It never runs the module system, so a wrapper that uses
# `imports` or `lib.mkForce` is silently ignored — that is how the v1 installer
# failed. This file is therefore a function that returns one complete attrset,
# built with `//` and nothing else.
#
# The installer writes a one-line file that calls it:
#
#   import /iso/sunflake/modules/installer/_disko-wrapper.nix {
#     device = "/dev/nvme0n1";
#     hostDisko = /iso/sunflake/modules/hosts/tower-amd/_disko.nix;
#   }
#
# Every partition whose content is a LUKS device gets a `passwordFile`, so the
# two passphrases come from files under /run instead of an interactive prompt.
# The LUKS device's `name` is the suffix, which is what the installer's host
# table must agree with (`modules/checks/installer` asserts that it does).
#
# The underscore is load-bearing: import-tree skips paths containing `/_`.
{ device, hostDisko }:
let
  base = import hostDisko;

  withPassphrase =
    partition:
    partition
    // {
      content = partition.content // {
        passwordFile = "/run/sunflake/luks-${partition.content.name}.pass";
      };
    };

  isLuks = partition: (partition ? content) && partition.content.type == "luks";

  wrapDisk =
    disk:
    disk
    // {
      device = device;
      content = disk.content // {
        partitions = builtins.mapAttrs (
          _name: p: if isLuks p then withPassphrase p else p
        ) disk.content.partitions;
      };
    };
in
base
// {
  disko = base.disko // {
    devices = base.disko.devices // {
      disk = builtins.mapAttrs (_name: wrapDisk) base.disko.devices.disk;
    };
  };
}
