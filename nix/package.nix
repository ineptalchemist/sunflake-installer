# The installer program as a package.
#
# `hostsPath` is the generated host table (nix/iso.nix); the program reads it
# at start-up, so the table has one source of truth. `buildGoModule` runs
# `go test` as its check, so `checks.sunflake-install = <package>` exercises
# the whole Go test suite.
{ pkgs, hostsPath }:
pkgs.buildGoModule {
  pname = "sunflake-install";
  version = "0.3.0";

  src = ../src;
  vendorHash = "sha256-zAmAvBQiaN/rD580AOOhXkOayDiNt1PFoxNIYHupgas=";

  ldflags = [ "-X main.hostsPath=${hostsPath}" ];

  env.CGO_ENABLED = "0";

  # Go names a `.` package from its module path's final segment (`installer`);
  # expose the command under the CLI name used by the ISO and the docs.
  postInstall = ''
    mv "$out/bin/installer" "$out/bin/sunflake-install"
  '';

  # Keep the lab runner (cmd/sunflake-hwlab) off the installer ISO: it is
  # its own package (nix/hwlab-package.nix), and excludedPackages narrows
  # only the build. The check phase still runs every package's tests,
  # hwlab's included.
  excludedPackages = [ "cmd/sunflake-hwlab" ];
}
