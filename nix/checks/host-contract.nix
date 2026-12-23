# Guards the installer's disko wrapper and the host table it serves.
#
# disko's plain-file mode imports the wrapper file and reads `disko.devices`
# from the result without the module system, so a wrapper built from `imports`
# or `lib.mkForce` evaluates to something incomplete and disko fails *after*
# the installer has started — the v1 installer failed exactly this way, at the
# partitioning step. This check imports the wrapper the same way disko does,
# for every host the installer offers, and fails the build if its shape is
# wrong. It also pins the facts the engine relies on and cannot check before a
# wipe: that `luksDevices` names exactly the LUKS devices in the layout, that
# the host imports both first-boot services (passwords and the prebuilt home
# activation), and that its explicitly named `desktopHome` configuration
# (`user@<host>-desktop`) exists. The full `user@<host>` profile is not staged
# by the installer; it is left for a later `rebuild home`.
#
# Everything it reads comes through the one data contract with sunflake:
# `inputs.sunflake.installer.hosts` for the host table, and the host's disko
# files from the locked sunflake tree (`${inputs.sunflake}/${host.diskoConfig}`)
# — never a relative path into a sibling checkout.
{ inputs }:
let
  system = "x86_64-linux";
  pkgs = inputs.nixpkgs.legacyPackages.${system};
  inherit (pkgs) lib;

  wrapper = ../disko-wrapper.nix;
  hosts = inputs.sunflake.installer.hosts;
  testDevice = "/dev/sunflake-test-disk";

  # The LUKS partitions of a wrapped layout, by device name.
  luksPartitions =
    disk: lib.filterAttrs (_: p: (p ? content) && p.content.type == "luks") disk.content.partitions;

  # Every LUKS device in the layout must get a passphrase file, and nothing
  # else may change: the device path and the password files are the whole
  # delta from the host's committed `_disko.nix`.
  problemsFor =
    name:
    let
      cfg = import wrapper {
        device = testDevice;
        hostDisko = "${inputs.sunflake}/${hosts.${name}.diskoConfig}";
      };
      disks = cfg.disko.devices.disk or { };
      disko = import "${inputs.sunflake}/${hosts.${name}.diskoConfig}";
      wrappedLuks = lib.concatMap (d: builtins.attrNames (luksPartitions d)) (builtins.attrValues disks);
      baseLuks = lib.concatMap (d: builtins.attrNames (luksPartitions d)) (
        builtins.attrValues disko.disko.devices.disk
      );

      hasOverride =
        v: lib.isAttrs v && (v ? _type || v ? _module || lib.any hasOverride (builtins.attrValues v));
    in
    lib.flatten [
      (lib.optional (disks == { }) "${name}: the wrapper produced no disko.devices.disk")
      (lib.optional (hasOverride cfg) "${name}: the wrapper still contains module-system values (imports / mkForce); disko's plain-file mode ignores them")
      (lib.mapAttrsToList (
        dname: d:
        lib.optional (
          d.device != testDevice
        ) "${name}: disk '${dname}.device' is not the installer's device (got ${toString d.device})"
      ) disks)
      (lib.optional (wrappedLuks != baseLuks)
        "${name}: the wrapper changed the set of LUKS devices (${toString wrappedLuks} vs ${toString baseLuks})"
      )
      (lib.concatMap (d: [
        (lib.mapAttrsToList (
          pname: p:
          lib.optional ((p.content.passwordFile or "") != "/run/sunflake/luks-${p.content.name}.pass")
            "${name}: LUKS partition '${pname}' has passwordFile '${
              p.content.passwordFile or "<unset>"
            }', expected /run/sunflake/luks-${p.content.name}.pass"
        ) (luksPartitions d))
      ]) (builtins.attrValues disks))
    ];

  hostProblems = lib.flatten (
    lib.mapAttrsToList (
      name: host:
      let
        system = inputs.sunflake.nixosConfigurations.${name}.config;
        expectedDesktopHome = "user@${name}-desktop";
        desktopHome = host.desktopHome or "";
      in
      problemsFor name
      ++ [
        (lib.optional (
          host.passwords != "firstboot"
        ) "${name}: passwords is '${host.passwords}'; the engine only implements 'firstboot'")
        (lib.optional (!(system.systemd.services ? sunflake-firstboot-passwords))
          "${name}: does not import sunflake's nixosModules.firstboot, so a fresh install has no account password"
        )
        (lib.optional (
          !(system.systemd.services ? sunflake-firstboot-home)
        ) "${name}: does not import sunflake's firstboot home activation service (sunflake-firstboot-home)")
        (lib.optional (desktopHome != expectedDesktopHome)
          "${name}: desktopHome is '${desktopHome}'; the installer prebuilds the base desktop profile '${expectedDesktopHome}'"
        )
        (lib.optional
          (desktopHome != "" && !(builtins.hasAttr desktopHome inputs.sunflake.homeConfigurations))
          "${name}: has no homeConfigurations.\"${desktopHome}\" for the installer's prebuilt desktop activation"
        )
        (lib.optional (!system.users.mutableUsers)
          "${name}: users.mutableUsers is false; the first-boot password service could not apply its hashes"
        )
        (lib.optional (
          builtins.sort (a: b: a < b) host.luksDevices != builtins.sort (a: b: a < b) (
            lib.concatMap (d: builtins.attrNames (luksPartitions d)) (
              builtins.attrValues (import "${inputs.sunflake}/${host.diskoConfig}").disko.devices.disk
            )
          )
        ) "${name}: luksDevices in the installer host table do not match the LUKS devices in _disko.nix")
      ]
    ) hosts
  );

  problems = lib.unique hostProblems;
in
{
  installer = pkgs.runCommand "sunflake-installer-check" { } ''
    set -eu
    ${lib.concatMapStringsSep "\n" (p: "echo \"error: ${p}\" >&2") problems}
    ${if problems == [ ] then "touch $out" else "exit 1"}
  '';
}
