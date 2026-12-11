{
  config,
  lib,
  pkgs,
  ...
}:

let
  cfg = config.programs.spogo;
  args =
    lib.optionals (cfg.socketPath != null) [
      "--socket"
      cfg.socketPath
    ]
    ++ lib.optionals (cfg.dbPath != null) [
      "--db"
      cfg.dbPath
    ]
    ++ [
      "--log-level"
      cfg.logLevel
    ]
    ++ cfg.extraArgs;
  environment = lib.mapAttrsToList (name: value: "${name}=${value}") cfg.environment;
in
{
  options.programs.spogo = {
    enable = lib.mkEnableOption "spogo";

    package = lib.mkOption {
      type = lib.types.package;
      default = pkgs.spogo or (pkgs.callPackage ../nix/package.nix { });
      defaultText = lib.literalExpression "pkgs.spogo";
      description = "The spogo package to install and run.";
    };

    socketPath = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      description = "Unix socket path for the daemon. Null uses spogo's default.";
    };

    dbPath = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = "${config.xdg.configHome}/spogo/events.db";
      description = "SQLite events database path. Lives beside spogo's auth storage by default.";
    };

    logLevel = lib.mkOption {
      type = lib.types.enum [
        "debug"
        "info"
        "warn"
        "error"
      ];
      default = "info";
      description = "Daemon log level.";
    };

    extraArgs = lib.mkOption {
      type = lib.types.listOf lib.types.str;
      default = [ ];
      description = "Extra arguments appended to `spogo daemon`.";
    };

    environment = lib.mkOption {
      type = lib.types.attrsOf lib.types.str;
      default = { };
      description = "Environment variables for the daemon service.";
    };
  };

  config = lib.mkIf cfg.enable {
    home.packages = [ cfg.package ];

    systemd.user.services.spogo = {
      Unit = {
        Description = "spogo daemon";
      };

      Service = {
        Type = "simple";
        ExecStart = "${cfg.package}/bin/spogo daemon ${lib.escapeShellArgs args}";
        Restart = "on-failure";
        RestartSec = 2;
        NoNewPrivileges = true;
        UMask = "0077";
      }
      // lib.optionalAttrs (environment != [ ]) {
        Environment = environment;
      };

      Install.WantedBy = [ "default.target" ];
    };
  };
}
