# The install medium: a minimal NixOS live ISO carrying the sunflake
# repository and the five rig inputs, plus `sunflake-install` — a terminal UI
# over the install runbook. It does *not* carry a pre-built system: the install
# is a normal `nixos-install --flake`, built from the sources on the stick, so
# it needs a network. The design is plan/sunflake-installer-v4-plan.md,
# building on plan/sunflake-installer-v3-plan.md.
#
#   nix build .#installerIso
#   sudo dd if=result/iso/*.iso of=/dev/sdX bs=4M status=progress conv=fsync
#
# The payload lands at /iso/sunflake (the sunflake tree, from the flake input),
# /iso/installer/disko-wrapper.nix (this repo's wrapper) and /iso/repos/<name>.
#
# Build from a clean tree: `inputs.sunflake.outPath` is the *tracked* tree of
# the locked sunflake, and this flake reads its own tracked tree, so an
# untracked file is silently missing. `git add -A` (or commit) first.
{
  self,
  inputs,
}:
let
  system = "x86_64-linux";
  inherit (inputs.nixpkgs) lib;
  pkgs = inputs.nixpkgs.legacyPackages.${system};

  # The one data contract with sunflake: hosts and repos.
  # - `hosts` is the installable-host table (diskoConfig, hardwareConfig,
  #   generateHardwareConfig, luksDevices, passwords, mountPoints). Paths are
  #   relative to the sunflake flake root on the ISO (/iso/sunflake).
  # - `repos` is [{ name; source; }], one per rig input; their sources are
  #   copied to /repos/<name> and the installer overrides them by path, which
  #   is what avoids a token on the installer.
  installerHosts = inputs.sunflake.installer.hosts;
  repos = inputs.sunflake.installer.repos;
  privateInputs = map (r: r.name) repos;

  # The JSON the engine reads: the same schema modules/installer produced in
  # sunflake — `{"privateInputs":[names...],"hosts":{...}}`.
  hostsFile = pkgs.writeText "sunflake-installer-hosts.json" (
    builtins.toJSON {
      inherit privateInputs;
      hosts = installerHosts;
    }
  );

  sunflakeInstall = pkgs.callPackage ./package.nix { hostsPath = hostsFile; };

  # The break-glass agent: a bash script over curl and jq, both already on the
  # ISO. It carries no endpoint and no key -- those are given on the machine.
  sunflakeAsk = pkgs.writeShellApplication {
    name = "sunflake-ask";
    runtimeInputs = [
      pkgs.curl
      pkgs.jq
    ];
    text = builtins.readFile ../bin/sunflake-ask.sh;
  };

  # disko's plain-file mode evaluates a wrapper that must not use the module
  # system; nix/checks/host-contract.nix asserts its shape for every host
  # above. Staged at /iso/installer/disko-wrapper.nix.
  diskoWrapper = ./disko-wrapper.nix;

  # The live system both ISOs share. The ssh variant adds a server and a key.
  installerLive = { pkgs, ... }: {
    # The minimal CD does not enable flakes globally. `nixos-install
    # --flake` passes the flags itself, but `nix eval` / `nix build` on
    # the live system need them.
    nix.settings.experimental-features = [
      "nix-command"
      "flakes"
    ];

    # Match core's setting (NixOS 26.11 flips the default to false).
    boot.zfs.forceImportRoot = false;

    # disko is the partitioner. Do *not* import
    # `disko.nixosModules.disko`: it would take over the live ISO's
    # fileSystems and LUKS definitions. `openssl passwd` hashes the
    # account passwords for the first-boot service. `vim`/`nano` are
    # escape hatches.
    environment.systemPackages = [
      inputs.disko.packages.${system}.disko
      sunflakeInstall
      sunflakeAsk
      pkgs.openssl
      pkgs.vim
      pkgs.nano
    ];

    # A root shell on the console: the installer runs as root.
    services.getty.autologinUser = lib.mkForce "root";

    # Start the installer on tty1 once. When it exits — done, failed, or
    # quit — the login shell continues to a root prompt on the same tty,
    # and tty2+ are normal root shells throughout (Ctrl-Alt-F2) for a
    # manual `nmcli` or a look around.
    system.activationScripts.sunflakeInstaller = ''
      install -d -m 700 /root
      cat > /root/.bash_profile <<'PROFILE'
      if [ "$(tty)" = "/dev/tty1" ] && [ ! -e /run/sunflake/done ]; then
        echo "Starting the sunflake installer. Ctrl-C leaves a root shell here;"
        echo "Ctrl-Alt-F2 opens another shell to set up the network by hand."
        /run/current-system/sw/bin/sunflake-install
      fi
      PROFILE
    '';

    isoImage.volumeID = "sunflake-installer";

    # The payload: the locked sunflake tree, this repo's disko wrapper and
    # the locked rig sources from sunflake's lock. The live system mounts
    # this volume at /iso, so the paths below are /iso/sunflake,
    # /iso/installer/disko-wrapper.nix and /iso/repos/<name>.
    isoImage.contents = [
      {
        source = inputs.sunflake.outPath;
        target = "/sunflake";
      }
      {
        source = ./disko-wrapper.nix;
        target = "/sunflake/modules/installer/_disko-wrapper.nix";
      }
    ]
    ++ map (r: {
      source = r.source;
      target = "/repos/${r.name}";
    }) repos;
  };

  # A debugging variant of the same ISO: root can log in over ssh on port 2222
  # with a throwaway key, so an agent can drive the installer on a machine whose
  # console is hard to type on. A separate output, so the default installer
  # carries no ssh server and no key at all. The key is public, not a secret,
  # but it does grant root on any machine booting this ISO: `pkill sshd` when
  # done, and the next boot has no server running.
  installerSshKeys = [
    # tower-temp: the original throwaway debug key.
    "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAICO+FPIuEyGCW/oxfkgJIyjpukwnsw1wgQ7pp4jdNDbE tower-temp"
    # portable-agent-tower: the agent's key during the v4 experiment.
    "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIJJyRCw3lS2ButfxRC9bTHs2wivKJHCIfZajBFdkQyRv portable-agent-tower"
  ];
  installerSshLive = { ... }: {
    services.openssh = {
      enable = true;
      ports = [ 2222 ];
      settings = {
        PermitRootLogin = "prohibit-password";
        PasswordAuthentication = false;
      };
    };
    users.users.root.openssh.authorizedKeys.keys = installerSshKeys;
  };

  mkInstaller =
    extraModules:
    lib.nixosSystem {
      inherit system;
      modules = [
        (inputs.nixpkgs.outPath + "/nixos/modules/installer/cd-dvd/installation-cd-minimal.nix")
        installerLive
      ]
      ++ extraModules;
    };

  configs = {
    installer = mkInstaller [ ];
    installer-ssh = mkInstaller [ installerSshLive ];
  };
in
{
  nixosConfigurations = configs;

  # Top-level rather than `packages.installerIso`: a package there would force
  # the installer while a host that reads `self.packages` is evaluated.
  installerIso = configs.installer.config.system.build.isoImage;
  installerSshIso = configs.installer-ssh.config.system.build.isoImage;

  sunflakeInstall = sunflakeInstall;
}
