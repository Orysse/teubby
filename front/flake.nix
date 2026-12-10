{
  description = "teubby-front: Teubby's pages (rooms, manage, admin, login, join, join-room, player, player login), served by nginx";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";

  outputs =
    { self, nixpkgs }:
    let
      systems = [
        "x86_64-linux"
        "aarch64-linux"
      ];
      forAllSystems = f: nixpkgs.lib.genAttrs systems (system: f nixpkgs.legacyPackages.${system});

      # The version lives in VERSION and tags the image.
      version = nixpkgs.lib.fileContents ./VERSION;
      rev = self.shortRev or self.dirtyShortRev or "dev";

      # Plain files, no build step: just copied into the store.
      mkSite =
        pkgs:
        pkgs.runCommand "teubby-front-${version}" { } ''
          cp -r --no-preserve=mode ${
            pkgs.lib.fileset.toSource {
              root = ./.;
              fileset = pkgs.lib.fileset.unions [
                ./index.html
                ./login.html
                ./join.html
                ./admin.html
                ./manage.html
                ./join_room.html
                ./player.html
                ./player_login.html
                ./static
              ];
            }
          } $out
          # Kiosks poll this to reload on a new front version (served no-store, see nginx.conf).
          echo ${version} > $out/version.txt
        '';

      mkNginxConf =
        pkgs:
        pkgs.replaceVars ./nginx.conf {
          mime = "${pkgs.nginx}/conf/mime.types";
          root = mkSite pkgs;
        };
    in
    {
      packages = forAllSystems (pkgs: {
        site = mkSite pkgs;
        default = mkSite pkgs;

        nginx-conf = mkNginxConf pkgs;

        image = pkgs.dockerTools.buildLayeredImage {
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
              "org.opencontainers.image.source" = "https://github.com/Orysse/teubby-front";
              "org.opencontainers.image.version" = version;
              "org.opencontainers.image.revision" = rev;
            };
          };
        };
      });

      apps = forAllSystems (pkgs: {
        # The image's nginx config on http://localhost:8080 (pages only: /api and /ws need teubby-back).
        preview = {
          type = "app";
          program = toString (
            pkgs.writeShellScript "teubby-front-preview" ''
              exec ${pkgs.nginx}/bin/nginx -e stderr -c ${mkNginxConf pkgs} -g 'daemon off;'
            ''
          );
        };
      });

      checks = forAllSystems (pkgs: {
        # nginx -t on the real config, plus a syntax check of every JS file.
        nginx-conf = pkgs.runCommand "teubby-front-check" { nativeBuildInputs = [ pkgs.nodejs ]; } ''
          ${pkgs.nginx}/bin/nginx -t -e stderr -c ${mkNginxConf pkgs}
          for f in ${mkSite pkgs}/static/*.js; do node --check "$f"; done
          touch $out
        '';
      });

      formatter = forAllSystems (pkgs: pkgs.nixfmt);
    };
}
