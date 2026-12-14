#!/usr/bin/env python3
"""Zero-dependency Python setup helper for the Nektar Robot Judge Hermes plugin.

Registers the local `nektar` Robot Judge 5-tool MCP server (`assert_fact`, `commit_rule`,
`adjudicate`, `verify`, `ledger`) via `hermes mcp add` and writes a starter
`<hermes_home>/nektar.json` gate configuration without touching any `nektar-memory` setup.

Usage:
    python3 setup_mcp.py [/path/to/nektar]
"""

from __future__ import annotations

import json
import os
import shutil
import subprocess
import sys
from pathlib import Path


def _hermes_home() -> Path:
    if env_home := os.environ.get("HERMES_HOME"):
        return Path(env_home)
    if local_app := os.environ.get("LOCALAPPDATA"):
        cand = Path(local_app) / "hermes"
        if cand.is_dir():
            return cand
    return Path.home() / ".hermes"


def _find_nektar_bin(explicit: str = "") -> str:
    if explicit and Path(explicit).is_file():
        return str(Path(explicit).resolve())
    if env_bin := os.environ.get("NEKTAR_BIN"):
        if Path(env_bin).is_file():
            return str(Path(env_bin).resolve())
    if on_path := shutil.which("nektar"):
        return str(Path(on_path).resolve())
    ext = ".exe" if os.name == "nt" else ""
    for cand in (
        Path(os.environ.get("LOCALAPPDATA", "")) / "nektar" / f"nektar{ext}",
        Path.home() / ".local" / "bin" / f"nektar{ext}",
    ):
        if cand.is_file():
            return str(cand.resolve())
    return ""


def main() -> int:
    explicit = sys.argv[1] if len(sys.argv) > 1 else ""
    nektar_bin = _find_nektar_bin(explicit)
    if not nektar_bin:
        print("nektar binary not found. Pass its path as arg 1 or install nektar on PATH.", file=sys.stderr)
        return 1

    print(f"Registering local nektar Robot Judge MCP -> {nektar_bin}")
    subprocess.run(
        ["hermes", "mcp", "add", "nektar", "--command", nektar_bin, "--args", "mcp", "--client", "hermes"],
        check=False,
    )

    home = _hermes_home()
    home.mkdir(parents=True, exist_ok=True)
    cfg_path = home / "nektar.json"
    if not cfg_path.is_file():
        cred_path = Path.home() / ".config" / "nektar" / "creds" / "hermes.cred.json"
        cfg_path.write_text(
            json.dumps(
                {
                    "nektar_bin": nektar_bin,
                    "credential": str(cred_path),
                    "mode": "strict",
                    "timeout_s": 10,
                },
                indent=2,
            )
            + "\n",
            encoding="utf-8",
        )
        if os.name != "nt":
            os.chmod(cfg_path, 0o600)
        print(f"Wrote starter gate config -> {cfg_path}")

    print("\nNext steps:")
    print("  1. Issue Hermes its self-custodied passport (stored outside any workspace):")
    print("       nektar agent keygen -out ~/.config/nektar/creds/hermes.identity.json")
    print(
        "       nektar agent grant -identity ~/.config/nektar/creds/hermes.identity.json "
        "-shard default -out ~/.config/nektar/creds/hermes.cred.json"
    )
    print("  2. Verify: hermes plugins doctor nektar && hermes mcp list")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
