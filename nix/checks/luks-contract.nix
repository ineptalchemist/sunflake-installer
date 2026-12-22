# Guards the LUKS contract the installer promises for the hosts it installs.
#
# The facts and their rationale are in luks-contract-facts.nix; the contract
# itself is plan/sunflake-installer-luks-acceptance.md. This check turns the
# facts into a build failure with one line per problem, and pins the crypttab
# stage 1 actually reads: a device is asked for exactly when the contract says
# so (the evaluated option is not the last word -- the file is).
{ inputs }:
let
  system = "x86_64-linux";
  pkgs = inputs.nixpkgs.legacyPackages.${system};
  inherit (pkgs) lib;

  facts = import ./luks-contract-facts.nix { inherit inputs; };
  inherit (facts) problems stage1Crypttabs;
in
{
  luks-contract = pkgs.runCommand "sunflake-installer-luks-contract-check" { } ''
    set -eu
    fail=0
    problem() { echo "error: $*" >&2; fail=1; }

    ${lib.concatMapStringsSep "\n" (p: "problem ${lib.escapeShellArg p}") problems}

    ${lib.concatMapStringsSep "\n" (
      h:
      lib.optionalString (h.path != null) ''
        # ${h.name}: the crypttab stage 1 reads.
        ${pkgs.coreutils}/bin/cat ${h.path}
        got="$(${pkgs.gawk}/bin/awk '
          BEGIN { sep = "" }
          # A line with no options field at all still prompts: only an
          # explicit noauto suppresses the ask.
          $1 !~ /^#/ && $1 != "" && $2 != "" {
            p = 1
            n = split($4, o, ",")
            for (i = 1; i <= n; i++) if (o[i] == "noauto") p = 0
            if (p) { printf "%s%s", sep, $1; sep = " " }
          }' ${h.path})"
        want="${lib.concatMapStrings (d: d + " ") h.prompts}"
        want="''${want% }"
        if [ "$got" != "$want" ]; then
          problem "${h.name}: stage 1 would ask for [$got], the contract says [$want] (one prompt per boot-critical device; the vault is noauto)"
        fi
      ''
    ) stage1Crypttabs}

    if [ "$fail" -ne 0 ]; then
      echo "The LUKS contract is plan/sunflake-installer-luks-acceptance.md: fix the host, the installer, or the contract." >&2
      exit 1
    fi
    echo "luks-contract: every host matches the contract" >&2
    touch $out
  '';
}
