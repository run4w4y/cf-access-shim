{
  description = "Loopback reverse proxy that injects Cloudflare Access service-token headers for CLIs";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    flake-utils.url = "github:numtide/flake-utils";
  };

  outputs = { self, nixpkgs, flake-utils }: flake-utils.lib.eachDefaultSystem (
    system:
    let
      pkgs = nixpkgs.legacyPackages.${system};
      fs = pkgs.lib.fileset;
      version = "0.1.0";

      cf-access-shim = pkgs.buildGoModule {
        pname = "cf-access-shim";
        inherit version;
        src = fs.toSource {
          root = ./.;
          fileset = fs.unions [
            ./go.mod
            ./main.go
            ./main_test.go
          ];
        };
        vendorHash = null;
        env.CGO_ENABLED = 0;
        ldflags = [
          "-s"
          "-w"
          "-X main.version=v${version}"
        ];
      };
    in
    {
      packages = {
        inherit cf-access-shim;
        default = cf-access-shim;
      };

      apps.default = flake-utils.lib.mkApp {
        drv = cf-access-shim;
      };

      devShells.default = pkgs.mkShell {
        packages = [ pkgs.go ];
      };
    }
  );
}
