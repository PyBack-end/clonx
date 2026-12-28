# Agent integration

ClonX remains a standalone CLI. Users can install and run it without an AI agent, account, or API key.

## MCP server

Build the MCP server alongside the CLI:

```sh
go build -o clonx ./cmd/clonx
go build -o clonx-mcp ./cmd/clonx-mcp
```

Configure an MCP-compatible client to launch `clonx-mcp` as a local stdio process. The server exposes a website-mirroring tool and requires the caller to affirm that it has permission to copy the target site. It runs locally and writes to its working directory; do not expose the stdio process as a public network service.

## Calling the CLI from an agent

For agents without MCP support, use a process/tool adapter:

```python
import subprocess

def mirror_website(url: str, *, authorized: bool) -> str:
    if not authorized:
        raise PermissionError("User authorization is required.")
    result = subprocess.run(
        ["clonx", "mirror", url],
        check=True, capture_output=True, text=True, timeout=300,
    )
    return result.stdout
```

The agent should obtain explicit user authorization before invoking ClonX and explain that backend services, APIs, logins, and databases are not included in a static mirror.

## Safety

- The MCP server refuses loopback, private and link-local addresses, and ignores HTTP proxy settings for static mirrors. With `render`, only the starting host is checked, because Chrome makes its own connections.
- Only mirror sites the user owns or is authorized to copy.
- Do not bypass authentication, paywalls, rate limits, or access controls.
- Keep output directories controlled by the local operator.
- Treat downloaded pages and files as untrusted input; do not execute them as part of an agent workflow.
