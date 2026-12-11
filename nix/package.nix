{
  lib,
  buildGoModule,
  version ? "0.13.3",
}:

buildGoModule {
  pname = "spogo";
  inherit version;

  src = ../.;

  vendorHash = "sha256-AuBrz91c1/IgSZHLf0DiGpuLJmDYcOyuVVTfSAtJdZQ=";

  env.CGO_ENABLED = "0";

  ldflags = [
    "-s"
    "-w"
    "-X"
    "github.com/steipete/spogo/internal/cli.version=${version}"
  ];

  subPackages = [ "cmd/spogo" ];

  meta = {
    description = "Power CLI for Spotify playback, search, library and queue management";
    homepage = "https://github.com/steipete/spogo";
    license = lib.licenses.mit;
    mainProgram = "spogo";
    platforms = lib.platforms.unix;
  };
}
