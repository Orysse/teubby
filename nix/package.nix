{ lib, buildGoModule, version }:

buildGoModule {
  pname = "teubby";
  inherit version;

  src = lib.fileset.toSource {
    root = ../.;
    fileset = lib.fileset.unions [ ../go.mod ../go.sum ../cmd ../internal ];
  };

  vendorHash = "sha256-lIyBVrdHwlQ/S7hqLHZmD6uVBnEgH0/m65VEi0mrhTc=";

  # Pure Go (modernc.org/sqlite): a static binary. checkPhase runs `go test`
  # on every package; the fake yt-dlp in internal/track/testdata uses #!/bin/sh.
  env.CGO_ENABLED = 0;
  ldflags = [ "-s" "-w" "-X teubby/internal/track.Version=${version}" ];

  meta = {
    description = "Fair per-person queue for an office watch-together room";
    mainProgram = "teubby";
    platforms = lib.platforms.linux;
  };
}
