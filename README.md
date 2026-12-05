# cf-access-shim

Lightweight loopback reverse proxy that attaches Cloudflare Access service-token
headers (`CF-Access-Client-Id` and `CF-Access-Client-Secret`) for CLIs that do
not support custom HTTP headers, such as `nomad`, `nomad-pack`, `vault`, and
`consul`.

Zero external Go dependencies. Supports streaming responses and WebSocket
upgrades (such as `nomad alloc logs -f` and `nomad alloc exec`).

## How it works

When you expose an administrative API behind Cloudflare Access with a Service
Token policy, every request must include `CF-Access-Client-Id` and
`CF-Access-Client-Secret` alongside the service's native auth token
(`NOMAD_TOKEN`, `VAULT_TOKEN`, `CONSUL_HTTP_TOKEN`).

`cf-access-shim` starts local `127.0.0.1` reverse proxies for whichever of
`NOMAD_ADDR`, `VAULT_ADDR`, and `CONSUL_HTTP_ADDR` are set, rewrites those
environment variables to the loopback addresses for the wrapped command, injects
the Cloudflare Access headers on every upstream request, and shuts down
automatically when the command exits.

## Installation

### Prebuilt binaries (GitHub Releases)

Static binaries for `linux/{amd64,arm64}` and `darwin/{amd64,arm64}` are
published on the [Releases](https://github.com/run4w4y/cf-access-shim/releases)
page alongside `checksums.txt`:

```sh
version="v0.1.0"
os="linux"   # or "darwin"
arch="amd64" # or "arm64"
archive="cf-access-shim_${version}_${os}_${arch}.tar.gz"
base="https://github.com/run4w4y/cf-access-shim/releases/download/${version}"

curl -fsSLO "${base}/${archive}"
curl -fsSLO "${base}/checksums.txt"
sha256sum --ignore-missing -c checksums.txt
tar -xzf "${archive}" cf-access-shim
install -m 0755 cf-access-shim /usr/local/bin/cf-access-shim
```

### Go

```sh
go install github.com/run4w4y/cf-access-shim@latest
```

### Nix flake

Run directly:

```sh
nix run github:run4w4y/cf-access-shim -- -- nomad status
```

Or add it as a flake input:

```nix
{
  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    cf-access-shim = {
      url = "github:run4w4y/cf-access-shim";
      inputs.nixpkgs.follows = "nixpkgs";
    };
  };
}
```

The package is exposed as `packages.<system>.default` and
`packages.<system>.cf-access-shim`.

## Usage

Export your Cloudflare Access service token and one or more upstream service
URLs:

```sh
export CF_ACCESS_CLIENT_ID="..."
export CF_ACCESS_CLIENT_SECRET="..."
export NOMAD_ADDR="https://nomad.example.com"
export NOMAD_TOKEN="..."
```

### Wrap a single command (ephemeral ports)

Starts one listener per configured `*_ADDR` on an ephemeral `127.0.0.1` port,
runs the command with rewritten `*_ADDR` values, exits with the command's exit
code, and cleans up all listeners:

```sh
cf-access-shim -- nomad status
cf-access-shim -- nomad-pack plan ./my-pack
cf-access-shim -- vault status
cf-access-shim -- consul members
```

To proxy only one service when multiple `*_ADDR` variables are set in your
shell, clear the others for that invocation:

```sh
VAULT_ADDR="" CONSUL_HTTP_ADDR="" cf-access-shim -- nomad status
```

### Foreground mode (fixed ports)

Run without `-- <command>` to keep the proxy open in the foreground on fixed
loopback ports and print `export` lines you can paste into another shell:

```sh
cf-access-shim
# export NOMAD_ADDR=http://127.0.0.1:14646
# export VAULT_ADDR=http://127.0.0.1:18200
# export CONSUL_HTTP_ADDR=http://127.0.0.1:18501
```

Stop with `Ctrl-C` or `SIGTERM`.

### GitHub Actions

This repository ships a composite action (`action.yml`) that downloads the
matching prebuilt release binary, verifies its SHA-256 checksum against
`checksums.txt`, and adds `cf-access-shim` to `PATH` (no Go toolchain required):

```yaml
steps:
  - uses: run4w4y/cf-access-shim@<commit-sha>

  - name: Deploy with Nomad
    env:
      CF_ACCESS_CLIENT_ID: ${{ secrets.CF_ACCESS_CLIENT_ID }}
      CF_ACCESS_CLIENT_SECRET: ${{ secrets.CF_ACCESS_CLIENT_SECRET }}
      NOMAD_ADDR: https://nomad.example.com
      NOMAD_TOKEN: ${{ secrets.NOMAD_TOKEN }}
    run: cf-access-shim -- nomad job run app.nomad.hcl
```

By default, the action installs the release pinned to that revision. Pass
`with: { version: v0.1.0 }` or `with: { version: latest }` to override it.

### Optional transparent CLI wrapper

If you want `nomad`, `vault`, or `consul` to route through `cf-access-shim`
automatically whenever Cloudflare Access credentials and a non-loopback address
are present in your environment, wrap the binary (for example via a shell
function or Nix `writeShellScriptBin`):

```sh
nomad() {
  if [ -z "${CF_ACCESS_SHIM_DISABLE:-}" ] \
    && [ -n "${CF_ACCESS_CLIENT_ID:-}" ] \
    && [ -n "${CF_ACCESS_CLIENT_SECRET:-}" ]; then
    case "${NOMAD_ADDR:-}" in
      ""|http://127.0.0.1:*|http://localhost:*|http://\[::1\]:*) ;;
      *) cf-access-shim -- nomad "$@"; return ;;
    esac
  fi
  command nomad "$@"
}
```

## Environment variables

| Variable | Required | Default | Description |
| --- | --- | --- | --- |
| `CF_ACCESS_CLIENT_ID` | Yes | — | Sent as `CF-Access-Client-Id` header |
| `CF_ACCESS_CLIENT_SECRET` | Yes | — | Sent as `CF-Access-Client-Secret` header |
| `NOMAD_ADDR` | One of the three | — | Upstream Nomad URL (`http://` or `https://`) |
| `VAULT_ADDR` | One of the three | — | Upstream Vault URL (`http://` or `https://`) |
| `CONSUL_HTTP_ADDR` | One of the three | — | Upstream Consul URL (`http://` or `https://`) |
| `CF_ACCESS_SHIM_NOMAD_PORT` | No | `14646` (or ephemeral) | Loopback port override for Nomad |
| `CF_ACCESS_SHIM_VAULT_PORT` | No | `18200` (or ephemeral) | Loopback port override for Vault |
| `CF_ACCESS_SHIM_CONSUL_PORT` | No | `18501` (or ephemeral) | Loopback port override for Consul |

## Development

With Nix and `direnv`:

```sh
direnv allow
go test -v -race ./...
```

Or without `direnv`:

```sh
nix develop --command go test -v -race ./...
```

## License

[MIT](LICENSE)
