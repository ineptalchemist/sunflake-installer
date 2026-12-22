# sunflake-installer — the install medium for the sunflake NixOS configuration.
#
# A plain flake (no flake-parts/import-tree). It owns the installer — the Go
# engine/TUI, the live ISO recipe, the host-contract checks, the VM tests and
# the CI — and consumes everything host-side through one data contract with
# sunflake: `inputs.sunflake.installer = { hosts; repos; }`.
#
# The new ISO payload layout is documented in nix/iso.nix.
{
  description = "sunflake-installer — the NixOS install medium for sunflake: a live ISO with a terminal UI over the install runbook";

  inputs = {
    # The locked sunflake is the source of truth for hosts and rig sources;
    # a host change here is `nix flake update sunflake` there.
    sunflake.url = "github:ineptalchemist/sunflake";

    # One nixpkgs and one disko across the two flakes, so the live system and
    # the hosts it installs cannot disagree about either.
    nixpkgs.follows = "sunflake/nixpkgs";
    disko.follows = "sunflake/disko";
  };

  outputs =
    {
      self,
      sunflake,
      nixpkgs,
      disko,
    }:
    let
      system = "x86_64-linux";
      pkgs = nixpkgs.legacyPackages.${system};
      # The args as a `inputs`-shaped set, the shape the imported nix files
      # below expect.
      inputs = {
        inherit
          self
          sunflake
          nixpkgs
          disko
          ;
      };

      iso = import ./nix/iso.nix { inherit self inputs; };
      sunflakeInstall = iso.sunflakeInstall;
      # The guarded hardware runner for the LUKS lab: built and tested here,
      # deliberately not part of the ISO.
      hwlab = pkgs.callPackage ./nix/hwlab-package.nix { };
    in
    {
      nixosConfigurations = iso.nixosConfigurations;
      installerIso = iso.installerIso;
      installerSshIso = iso.installerSshIso;

      packages.${system} = {
        sunflake-install = sunflakeInstall;
        sunflake-hwlab = hwlab;
      };

      # Go for working on src/ (the engine and the TUI).
      devShells.${system}.installer = pkgs.mkShell {
        packages = [
          pkgs.go
          pkgs.gopls
        ];
      };

      formatter.${system} = pkgs.nixfmt-tree;

      # Host contract, plus the Go source checks: `sunflake-install` runs
      # `go test` (buildGoModule's check), and gofmt/go vet cover the rest.
      checks.${system} =
        (import ./nix/checks/host-contract.nix { inherit inputs; })
        // (import ./nix/checks/luks-contract.nix { inherit inputs; })
        // {
          sunflake-install = sunflakeInstall;
          sunflake-hwlab = hwlab;
        }
        // (import ./nix/checks/go.nix {
          inherit pkgs;
          src = ./src;
        });

      # Not a standard output, so `nix flake check` does not follow it: both
      # e2e tests need KVM and (e2e/e2ePlain) a network outside the sandbox.
      # `nix build .#installerTests.smoke` is the one to run before writing a
      # USB stick; CI runs it in the installer VM smoke job.
      installerTests =
        (import ./nix/tests/vm.nix {
          inherit self inputs;
        }).installerTests;
    };
}
