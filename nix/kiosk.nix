{ config, lib, pkgs, ... }:

let
  cfg = config.services.teubby-kiosk;
  home = "/var/lib/teubby-kiosk";
  launch = pkgs.writeShellScript "teubby-kiosk" ''
    exec ${lib.getExe pkgs.chromium} --kiosk --autoplay-policy=no-user-gesture-required \
      --user-data-dir=${home} ${lib.escapeShellArg cfg.url}
  '';
in
{
  options.services.teubby-kiosk = {
    enable = lib.mkEnableOption "the Teubby room player kiosk (Chromium in cage)";
    url = lib.mkOption {
      type = lib.types.str;
      example = "https://teubby.example.com/player";
      description = "Player page URL. The first time, log in on /player/login with a token from `teubby player create` (kubectl exec into teubby-back).";
    };
  };

  config = lib.mkIf cfg.enable {
    users.users.teubby-kiosk = { isNormalUser = true; inherit home; createHome = true; };

    services.cage = {
      enable = true;
      user = "teubby-kiosk";
      program = launch;
    };
    # A crashed browser is restarted by systemd.
    systemd.services."cage-tty1".serviceConfig.Restart = lib.mkForce "always";
  };
}
