{
  description = "teubby-back: Teubby's Go server (queues, rotation, votes, auth, WebSocket)";

  # nixpkgs-unstable on purpose: yt-dlp must follow YouTube changes closely.
  # `nix flake update` (or the Renovate lock PR) is the yt-dlp update procedure.
  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixpkgs-unstable";

  outputs =
    { self, nixpkgs }:
    let
      systems = [
        "x86_64-linux"
        "aarch64-linux"
      ];
      forAll = f: nixpkgs.lib.genAttrs systems (system: f nixpkgs.legacyPackages.${system});

      # The version lives in VERSION and tags the image.
      version = nixpkgs.lib.fileContents ./VERSION;
      rev = self.shortRev or self.dirtyShortRev or "dev";
    in
    {
      packages = forAll (
        pkgs:
        let
          teubby = pkgs.callPackage ./nix/package.nix { inherit version; };
          # teubby only runs `yt-dlp -J` (metadata): no ffmpeg, rtmp, AtomicParsley or keyring.
          yt-dlp = pkgs.yt-dlp.override {
            ffmpegSupport = false;
            rtmpSupport = false;
            atomicparsleySupport = false;
            withSecretStorage = false;
          };
        in
        {
          inherit teubby;
          default = teubby;

          image = pkgs.dockerTools.buildLayeredImage {
            name = "ghcr.io/orysse/teubby-back";
            tag = version;
            # Everything lands in /bin, so yt-dlp and deno are on PATH.
            contents = [
              teubby
              yt-dlp
              pkgs.deno
              pkgs.cacert
              pkgs.tzdata
              pkgs.dockerTools.fakeNss
            ];
            extraCommands = "mkdir -m 1777 tmp";
            config = {
              Cmd = [
                "/bin/teubby"
                "serve"
              ];
              User = "65534:65534";
              ExposedPorts."8080/tcp" = { };
              Env = [
                "PATH=/bin"
                "SSL_CERT_FILE=${pkgs.cacert}/etc/ssl/certs/ca-bundle.crt"
                "ZONEINFO=${pkgs.tzdata}/share/zoneinfo"
                "TZDIR=${pkgs.tzdata}/share/zoneinfo"
                "HOME=/tmp" # yt-dlp and deno caches
                "TEUBBY_LISTEN_ADDR=:8080"
                "TEUBBY_DB_PATH=/data/teubby.db"
                "TEUBBY_YTDLP_PATH=/bin/yt-dlp"
              ];
              Labels = {
                "org.opencontainers.image.source" = "https://github.com/Orysse/teubby-back";
                "org.opencontainers.image.version" = version;
                "org.opencontainers.image.revision" = rev;
              };
            };
          };
        }
      );

      devShells = forAll (pkgs: {
        default = pkgs.mkShell {
          packages = with pkgs; [
            go
            gopls
            yt-dlp
            deno
          ];
        };
      });

      # The package's checkPhase runs `go test ./...`.
      checks = forAll (pkgs: {
        teubby = self.packages.${pkgs.stdenv.hostPlatform.system}.teubby;
      });

      nixosModules.teubby-kiosk = ./nix/kiosk.nix;

      formatter = forAll (pkgs: pkgs.nixfmt);
    };
}
