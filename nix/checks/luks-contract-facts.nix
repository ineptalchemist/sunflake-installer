# The LUKS contract's facts, as data: what the installer promises for each
# host it installs, read from the locked inputs.
#
# The contract is plan/sunflake-installer-luks-acceptance.md. Its facts are
# split across two repositories: the passphrases the engine collects come
# from the host table (sunflake modules/installer-manifest.nix), and what
# stage 1 asks for comes from each host's evaluated NixOS configuration
# (boot.initrd.luks.devices.<name>.crypttabExtraOpts). This joins them.
#
# Kept separate from luks-contract.nix (the check) so
# luks-contract-selftest.sh can evaluate the facts with one input broken and
# see the problem appear, without building anything.
{ inputs }:
let
  system = "x86_64-linux";
  pkgs = inputs.nixpkgs.legacyPackages.${system};
  inherit (pkgs) lib;

  hosts = inputs.sunflake.installer.hosts;
  configOf = name: inputs.sunflake.nixosConfigurations.${name}.config;

  sorted = list: builtins.sort (a: b: a < b) list;
  shows = list: "[${lib.concatStringsSep " " list}]";

  # /dev/mapper/vault -> vault; a device that is not a mapper -> null.
  mapperOf =
    fs:
    let
      m = builtins.match "/dev/mapper/([A-Za-z0-9._-]+)" (fs.device or "");
    in
    if m == null then null else builtins.head m;

  # A filesystem the boot cannot do without: root, anything marked
  # neededForBoot, or anything mounted from stage 1 (x-initrd.mount).
  bootCritical =
    fs:
    (fs.mountPoint or null) == "/"
    || (fs.neededForBoot or false)
    || lib.elem "x-initrd.mount" (fs.options or [ ]);

  # The LUKS devices whose passphrase stage 1 asks for: every initrd crypttab
  # entry without `noauto` (crypttab(5): "This device will not be added to
  # cryptsetup.target").
  prompting =
    luks:
    builtins.filter (d: !(lib.elem "noauto" (luks.${d}.crypttabExtraOpts or [ ]))) (
      builtins.attrNames luks
    );

  problemsFor =
    name:
    let
      cfg = configOf name;
      host = hosts.${name};
      luks = cfg.boot.initrd.luks.devices;
      luksNames = builtins.attrNames luks;
      prompts = prompting luks;
      filesystems = lib.mapAttrsToList (mountPoint: fs: fs // { inherit mountPoint; }) cfg.fileSystems;
      bootDevices = lib.unique (
        lib.filter (d: d != null) (map mapperOf (lib.filter bootCritical filesystems))
      );
      data = cfg.fileSystems."/data" or null;
      dataInTable = lib.elem "/mnt/data" host.mountPoints;
      triesOf = d: lib.filter (o: lib.hasPrefix "tries=" o) (luks.${d}.crypttabExtraOpts or [ ]);
      units = cfg.systemd.units;
      # A unit pulls the vault in if it depends on the /data mount, or names
      # data.mount / the vault's cryptsetup unit in any dependency field.
      # RequiresMountsFor takes paths, so "/data" is checked as a prefix.
      pullsVaultIn =
        u:
        let
          uc = units.${u}.unitConfig or { };
          mountPaths = uc.RequiresMountsFor or [ ];
        in
        lib.any (s: s == "/data" || lib.hasPrefix "/data/" s) mountPaths
        || builtins.match ".*(data\\.mount|systemd-cryptsetup@vault).*" (builtins.toJSON uc) != null;
      stage1 = cfg.boot.initrd.systemd.enable;
      crypttabPath = cfg.boot.initrd.systemd.contents."/etc/crypttab".source or null;
    in
    lib.flatten [
      # --- Install: one passphrase per LUKS header the install will touch.
      (lib.optional (sorted host.luksDevices != sorted luksNames)
        "${name}: the installer collects passphrases for ${shows host.luksDevices}, but the installed system's LUKS devices are ${shows luksNames}: the answers file and the initrd would disagree"
      )
      (lib.optional (luksNames != [ ] && !stage1)
        "${name}: stage 1 is not systemd's, and noauto is only honoured there (crypttabExtraOpts: \"Only used with systemd stage 1\")"
      )

      # --- Boot: ask only for what the boot needs; the vault never comes up alone.
      (lib.concatMap (
        d:
        let
          passphraseOnly = (luks.${d}.keyFile or null) == null;
          promptsAtBoot = lib.elem d prompts;
          bootNeeds = lib.elem d bootDevices;
        in
        [
          (lib.optional (passphraseOnly && bootNeeds && !promptsAtBoot)
            "${name}: stage 1 cannot unlock '${d}', which a filesystem mounted at boot uses: it is noauto (crypttabExtraOpts: ${
              shows (luks.${d}.crypttabExtraOpts or [ ])
            })"
          )
          (lib.optional (passphraseOnly && !bootNeeds && promptsAtBoot)
            "${name}: stage 1 asks for '${d}' at boot although no filesystem mounted at boot uses it -- the vault-on-demand policy keeps such devices noauto (sunflake modules/system/storage). If a prompt is intended here, add an exception to this check with a comment saying why"
          )
          (lib.optional (lib.elem "tries=1" (triesOf d)) "${name}: '${d}' sets tries=1, so one mistyped passphrase fails the boot instead of asking again")
        ]
      ) luksNames)

      # --- /data: declared by the layout, mounted only on demand.
      (lib.optional (dataInTable != (data != null))
        "${name}: the disko layout ${
          if dataInTable then "declares" else "does not declare"
        } /mnt/data, but the installed system ${
          if data != null then "has" else "has no"
        } /data filesystem: what the install mounts and what boots is not the same system"
      )
      (lib.optional (data != null && !(lib.elem "noauto" (data.options or [ ])))
        "${name}: /data mounts at boot (options: ${shows (data.options or [ ])}) -- it must stay noauto, or it pulls the vault into stage 1"
      )
      (lib.optional (
        data != null && (data.neededForBoot or false)
      ) "${name}: /data is neededForBoot -- the vault would have to be unlocked in stage 1")
      (lib.optional (data != null && luks ? vault && mapperOf data != "vault")
        "${name}: /data is backed by ${data.device or "<no device>"}, not /dev/mapper/vault -- the vault passphrase would not open it, and its own passphrase would open something else"
      )
      (map (
        u:
        "${name}: unit ${u} references data.mount or the vault's cryptsetup unit; nothing at boot may pull the vault in -- see plan/sunflake-installer-luks-acceptance.md"
      ) (builtins.filter pullsVaultIn (builtins.attrNames units)))

      # --- Stage 1's crypttab exists exactly when the host has LUKS devices.
      (lib.optional (stage1 && (luksNames != [ ]) != (crypttabPath != null))
        "${name}: ${
          if luksNames != [ ] then
            "has LUKS devices but no /etc/crypttab in stage 1"
          else
            "has no LUKS devices but stage 1 still carries an /etc/crypttab"
        }"
      )
    ];
in
{
  problems = lib.unique (lib.concatMap problemsFor (builtins.attrNames hosts));

  # The crypttab file stage 1 actually reads, with the devices whose
  # passphrase it will ask for. The check builds the file and compares what
  # an awk over it says with `prompts` -- the evaluated option is not the last
  # word on what the initrd reads.
  stage1Crypttabs = map (
    name:
    let
      cfg = configOf name;
    in
    {
      inherit name;
      path = cfg.boot.initrd.systemd.contents."/etc/crypttab".source or null;
      prompts = prompting cfg.boot.initrd.luks.devices;
    }
  ) (builtins.attrNames hosts);
}
