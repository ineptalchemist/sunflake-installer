# sunflake-hwlab: the guarded hardware runner for the LUKS lab.
#
# It is not on the installer ISO and never is: it runs on the machine that
# owns the disks (tower-amd-plain), as root, and it is the only thing allowed
# to touch them. `buildGoModule` runs `go test` as its check, so
# `checks.sunflake-hwlab` exercises the whole hwlab test suite (allowlist,
# approval refusal, serial parsing, locking, the secret scan).
{ pkgs }:
pkgs.buildGoModule {
  pname = "sunflake-hwlab";
  version = "0.1.0";

  src = ../src;
  vendorHash = "sha256-zAmAvBQiaN/rD580AOOhXkOayDiNt1PFoxNIYHupgas=";

  # The module has several commands now; build only this one.
  subPackages = [ "cmd/sunflake-hwlab" ];

  # subPackages also narrows the check phase, and here the whole point is
  # the library's tests (allowlist, approval, locking, the scanner), so run
  # the full suite.
  checkPhase = ''
    runHook preCheck
    go test ./...
    runHook postCheck
  '';

  env.CGO_ENABLED = "0";
}
