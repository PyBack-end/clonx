# ClonX

ClonX mirrors websites you own or have explicit permission to copy. It saves a local copy that can be inspected and served from your machine.

## Install

Requires the Go version declared in [go.mod](go.mod).

```sh
go install github.com/PyBack-end/clonx/cmd/clonx@latest
clonx version
clonx doctor
```

Alternatively, download a platform archive from [Releases](https://github.com/PyBack-end/clonx/releases), extract it, and put the executable on your `PATH`.

Build from source:

```sh
git clone https://github.com/PyBack-end/clonx.git
cd clonx
go build -o clonx ./cmd/clonx
sudo install -m 755 clonx /usr/local/bin/clonx
```

## CLI

```sh
# Mirror a static/server-rendered site
clonx mirror https://example.com

# Render a JavaScript-heavy site (requires Chrome/Chromium)
clonx mirror https://example.com --render

# Mirror and serve immediately
clonx mirror https://example.com --serve 127.0.0.1:8080

# Serve an existing mirror, inspect it, and check dependencies
clonx serve --addr 127.0.0.1:8080 clones/example.com
clonx inspect clones/example.com
clonx doctor
clonx version
clonx --help
```

Static output is written under `clones/<hostname>/`. Rendered output is written under `clones/<name>/mirror/`. The server binds to loopback by default. Use an explicit non-loopback address only when you intend to expose the mirror to your network.

Run `clonx mirror --help` for `--out`, `--name`, `--pages`, `--depth`, `--workers`, `--timeout`, `--render`, and `--serve`. Options can appear before or after the URL. The original `clonx -render URL` flag interface remains supported.

## Agent integration

ClonX works independently of AI agents, accounts, or API keys. Agent integrations are optional wrappers around the same mirroring functionality. See [Agent integration](docs/agents.md) and `examples/agents`.

## Limitations

A mirror is not a backup of the original hosting environment. Server-side APIs, databases, authentication providers, form submissions, serverless functions, environment variables, DNS, deployment configuration, and secrets are not recovered. Runtime-generated URLs and some browser-only resources may also be missed. Obtain or rebuild the original backend separately.

## Responsible use

Only mirror websites you own or have explicit permission to copy. Respect applicable laws, contractual restrictions, privacy obligations, and third-party content licenses. ClonX does not bypass authentication or access controls.

## Development

```sh
go test ./...
go vet ./...
```

A license must be selected and added before redistribution as open-source software is authorized.
