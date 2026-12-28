"""Minimal agent/tool adapter for the standalone ClonX CLI."""
from __future__ import annotations
import subprocess

def mirror_site(url: str, *, authorized: bool) -> str:
    if not authorized:
        raise PermissionError("The user must confirm they own or may copy this site.")
    result = subprocess.run(
        ["clonx", "mirror", url], check=True, capture_output=True,
        text=True, timeout=300,
    )
    return result.stdout

if __name__ == "__main__":
    import argparse
    parser = argparse.ArgumentParser()
    parser.add_argument("url")
    parser.add_argument("--authorized", action="store_true")
    args = parser.parse_args()
    print(mirror_site(args.url, authorized=args.authorized))
