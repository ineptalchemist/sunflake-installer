# The Go source checks: gofmt (nothing unformatted) and `go vet ./...`.
# `checks.sunflake-install = <package>` in flake.nix covers `go test`, since
# buildGoModule runs it as the derivation's check.
{
  pkgs,
  src,
}:
let
  vendorHash = "sha256-zAmAvBQiaN/rD580AOOhXkOayDiNt1PFoxNIYHupgas=";
in
{
  go-fmt =
    pkgs.runCommand "sunflake-install-go-fmt"
      {
        nativeBuildInputs = [ pkgs.go ];
      }
      ''
        cp -r ${src} ./src
        chmod -R u+w ./src
        cd ./src
        gofmt -l . > unformatted.txt
        if [ -s unformatted.txt ]; then
          echo "unformatted Go files:" >&2
          cat unformatted.txt >&2
          exit 1
        fi
        touch "$out"
      '';

  go-vet = pkgs.buildGoModule {
    pname = "sunflake-install-go-vet";
    version = "0.3.0";
    inherit src vendorHash;
    env.CGO_ENABLED = "0";
    doCheck = false;
    buildPhase = ''
      runHook preBuild
      go vet ./...
      runHook postBuild
    '';
    installPhase = ''
      touch "$out"
    '';
  };
}
