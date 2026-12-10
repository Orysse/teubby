{
  description = "teubby: Teubby's Go server (queues, rotation, votes, auth, WebSocket) and its pages (front/, nginx)";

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

      # One version for everything: VERSION tags both images and fills the front's /version.txt.
      version = nixpkgs.lib.fileContents ./VERSION;
      rev = self.shortRev or self.dirtyShortRev or "dev";

      # The front: plain files, no build step, just copied into the store.
      mkSite =
        pkgs:
        pkgs.runCommand "teubby-front-${version}" { } ''
          cp -r --no-preserve=mode ${
            pkgs.lib.fileset.toSource {
              root = ./front;
              fileset = pkgs.lib.fileset.unions [
                ./front/index.html
                ./front/login.html
                ./front/join.html
                ./front/admin.html
                ./front/manage.html
                ./front/join_room.html
                ./front/player.html
                ./front/player_login.html
                ./front/static
              ];
            }
          } $out
          # Kiosks poll this to reload on a new front version (served no-store, see front/nginx.conf).
          echo ${version} > $out/version.txt
        '';

      mkNginxConf =
        pkgs:
        pkgs.replaceVars ./front/nginx.conf {
          mime = "${pkgs.nginx}/conf/mime.types";
          root = mkSite pkgs;
        };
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
                "org.opencontainers.image.source" = "https://github.com/Orysse/teubby";
                "org.opencontainers.image.version" = version;
                "org.opencontainers.image.revision" = rev;
              };
            };
          };

          front = mkSite pkgs;

          # nginx serving front/, as 65534:65534 on 8080; writes only to /tmp.
          front-image = pkgs.dockerTools.buildLayeredImage {
            name = "ghcr.io/orysse/teubby-front";
            tag = version;
            contents = [ pkgs.dockerTools.fakeNss ];
            extraCommands = "mkdir -m 1777 tmp";
            config = {
              Cmd = [
                "${pkgs.nginx}/bin/nginx"
                "-e"
                "stderr"
                "-c"
                "${mkNginxConf pkgs}"
                "-g"
                "daemon off;"
              ];
              User = "65534:65534";
              ExposedPorts."8080/tcp" = { };
              Labels = {
                "org.opencontainers.image.source" = "https://github.com/Orysse/teubby";
                "org.opencontainers.image.version" = version;
                "org.opencontainers.image.revision" = rev;
              };
            };
          };
        }
      );

      apps = forAll (pkgs: {
        # The front image's nginx on http://localhost:8080 (pages only: /api and /ws need the back).
        front-preview = {
          type = "app";
          program = toString (
            pkgs.writeShellScript "teubby-front-preview" ''
              exec ${pkgs.nginx}/bin/nginx -e stderr -c ${mkNginxConf pkgs} -g 'daemon off;'
            ''
          );
        };
      });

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

      checks = forAll (pkgs: {
        # The package's checkPhase runs `go test ./...`.
        teubby = self.packages.${pkgs.stdenv.hostPlatform.system}.teubby;
        # nginx -t on the front's real config, plus a syntax check of every JS file.
        front = pkgs.runCommand "teubby-front-check" { nativeBuildInputs = [ pkgs.nodejs ]; } ''
          ${pkgs.nginx}/bin/nginx -t -e stderr -c ${mkNginxConf pkgs}
          for f in ${mkSite pkgs}/static/*.js; do node --check "$f"; done
          touch $out
        '';
      });

      nixosModules.teubby-kiosk = ./nix/kiosk.nix;

      formatter = forAll (pkgs: pkgs.nixfmt);
    };
}
