{
  description = "spogo - Spotify, but make it terminal";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
  };

  outputs =
    { self, nixpkgs }:
    let
      systems = [
        "x86_64-linux"
        "aarch64-linux"
        "x86_64-darwin"
        "aarch64-darwin"
      ];
      forAllSystems = f: nixpkgs.lib.genAttrs systems (system: f nixpkgs.legacyPackages.${system});
      mkSpogo = pkgs: pkgs.callPackage ./nix/package.nix { };
    in
    {
      packages = forAllSystems (
        pkgs:
        let
          spogo = mkSpogo pkgs;
        in
        {
          inherit spogo;
          default = spogo;
        }
      );

      apps = forAllSystems (pkgs: {
        default = {
          type = "app";
          program = "${self.packages.${pkgs.stdenv.hostPlatform.system}.spogo}/bin/spogo";
        };
      });

      overlays.default = final: _prev: {
        spogo = mkSpogo final;
      };

      homeManagerModules = {
        default = import ./nix/hm-module.nix;
        spogo = self.homeManagerModules.default;
      };
    };
}
