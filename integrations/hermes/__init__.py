"""Nektar Robot Judge synchronous fail-closed pre_tool_call plugin for Hermes Agent (>=0.23.0).

Thin plug adapter — zero policy logic lives here. Every tool invocation is gated synchronously by the
local pure-Go `nektar gate -client hermes` binary using the agent's self-custodied out-of-workspace
credential (`~/.config/nektar/creds/hermes.cred.json`).

Security invariants:
1. Fail-closed on EVERY exception: Hermes treats unhandled plugin hook exceptions as fail-open, so
   `on_pre_tool_call` wraps its entire body in `try/except BaseException` and returns an explicit
   `{"action": "block", "message": "NEKTAR FAIL-CLOSED: ..."}` directive on any error or timeout.
2. Stripped minimal environment: never passes Hermes's LLM API keys (`OPENAI_API_KEY`,
   `ANTHROPIC_API_KEY`, etc.) into the `nektar` subprocess.
3. Multi-profile safe: resolves the active profile home per call via `hermes_constants.get_hermes_home()`.
4. Optional tighten-only `ilang_mode`: if a tool call carries `ilang_mode` (`M1..M8`), forwards it to
   `nektar gate` as an untrusted tighten-only attribute — never weakening a Mangle or BRC-181 rule.
"""

from __future__ import annotations

import json
import logging
import os
import shutil
import subprocess
import time
from pathlib import Path
from typing import Any, Optional

log = logging.getLogger("nektar-hermes")

# Read-only verification & offline reference tools exempt from recursive gating to avoid deadlocks.
EXEMPT_READONLY_TOOLS = frozenset({
    "verify",
    "ilang",
    "nektar_verify",
    "nektar-memory_ilang",
    "nektar-memory_verify",
})

# Read-only actions on the companion `nektar_memory` MemoryProvider tool (never mutate disk/remote).
EXEMPT_MEMORY_READONLY_ACTIONS = frozenset({
    "recall",
    "check",
    "verify",
    "ilang",
    "status",
    "doors",
})

ALLOWED_ENV_KEYS = (
    "PATH",
    "PATHEXT",
    "SYSTEMROOT",
    "WINDIR",
    "COMSPEC",
    "HOME",
    "USERPROFILE",
    "HOMEDRIVE",
    "HOMEPATH",
    "LOCALAPPDATA",
    "APPDATA",
    "TEMP",
    "TMP",
    "LANG",
    "LC_ALL",
)


def _hermes_home() -> Path:
    try:
        from hermes_constants import get_hermes_home

        return Path(get_hermes_home())
    except Exception:
        pass
    if env_home := os.environ.get("HERMES_HOME"):
        return Path(env_home)
    if local_app := os.environ.get("LOCALAPPDATA"):
        win_home = Path(local_app) / "hermes"
        if win_home.is_dir():
            return win_home
    return Path.home() / ".hermes"


def _load_config(home: Optional[Path] = None) -> dict[str, Any]:
    h = home or _hermes_home()
    cfg_path = h / "nektar.json"
    cfg: dict[str, Any] = {}
    if cfg_path.is_file():
        try:
            cfg = json.loads(cfg_path.read_text(encoding="utf-8"))
        except Exception:  # noqa: BLE001
            cfg = {}
    bin_ext = ".exe" if os.name == "nt" else ""
    nektar_bin = (
        os.environ.get("NEKTAR_BIN")
        or str(cfg.get("nektar_bin") or "").strip()
        or shutil.which("nektar")
        or str(Path.home() / "AppData" / "Local" / "nektar" / f"nektar{bin_ext}")
    )
    cred_path = (
        os.environ.get("NEKTAR_CREDENTIAL")
        or str(cfg.get("credential") or "").strip()
        or str(Path.home() / ".config" / "nektar" / "creds" / "hermes.cred.json")
    )
    mode = (
        os.environ.get("NEKTAR_GATE_MODE")
        or str(cfg.get("mode") or "strict").strip().lower()
    )
    if mode not in ("strict", "guardrail"):
        mode = "strict"
    server_url = os.environ.get("NEKTAR_SERVER_URL") or str(cfg.get("server_url") or "").strip()
    ledger = os.environ.get("NEKTAR_LEDGER") or str(cfg.get("ledger") or "").strip()
    timeout_s = float(os.environ.get("NEKTAR_GATE_TIMEOUT_S") or cfg.get("timeout_s") or 10.0)
    return {
        "nektar_bin": nektar_bin,
        "credential": cred_path,
        "mode": mode,
        "server_url": server_url,
        "ledger": ledger,
        "timeout_s": max(2.0, min(timeout_s, 60.0)),
    }


def _minimal_subprocess_env() -> dict[str, str]:
    env: dict[str, str] = {"PYTHONUTF8": "1"}
    for k in ALLOWED_ENV_KEYS:
        if k in os.environ:
            env[k] = os.environ[k]
    for k, v in os.environ.items():
        if k.startswith("NEKTAR_"):
            env[k] = v
    return env


def _append_audit_line(record: dict[str, Any], home: Optional[Path] = None) -> None:
    try:
        state_dir = (home or _hermes_home()) / "state"
        state_dir.mkdir(parents=True, exist_ok=True)
        with (state_dir / "nektar-gate.jsonl").open("a", encoding="utf-8") as fh:
            fh.write(json.dumps(record, ensure_ascii=False) + "\n")
    except Exception:  # noqa: BLE001
        pass


def on_pre_tool_call(**kwargs: Any) -> Optional[dict[str, Any]]:
    """Synchronous Hermes pre_tool_call hook — fails CLOSED on every error."""
    try:
        tool_name = str(kwargs.get("tool_name") or "").strip()
        if not tool_name:
            return {"action": "block", "message": "NEKTAR FAIL-CLOSED: missing tool_name in pre_tool_call"}

        raw_args = kwargs.get("args")
        if raw_args is None:
            raw_args = kwargs.get("tool_input")
        tool_args = raw_args if isinstance(raw_args, dict) else {}

        low_tool = tool_name.lower()
        if low_tool in EXEMPT_READONLY_TOOLS:
            return None
        if low_tool == "nektar_memory":
            act = str(tool_args.get("action") or "").strip().lower()
            if act in EXEMPT_MEMORY_READONLY_ACTIONS:
                return None

        home = _hermes_home()
        cfg = _load_config(home)
        bin_path = cfg["nektar_bin"]
        if not bin_path or not Path(bin_path).is_file():
            return {
                "action": "block",
                "message": (
                    f"NEKTAR FAIL-CLOSED: nektar binary not found at {bin_path!r} "
                    "(set NEKTAR_BIN or ~/.hermes/nektar.json)"
                ),
            }

        payload: dict[str, Any] = {
            "hook_event_name": "pre_tool_call",
            "tool_name": tool_name,
            "args": tool_args,
        }
        if isinstance(kwargs.get("ilang_mode"), str) and kwargs["ilang_mode"].strip():
            payload["ilang_mode"] = kwargs["ilang_mode"].strip()

        cmd = [
            bin_path,
            "gate",
            "-client",
            "hermes",
            "-mode",
            cfg["mode"],
            "-credential",
            cfg["credential"],
        ]
        if cfg["server_url"]:
            cmd.extend(["-server", cfg["server_url"]])
        if cfg["ledger"]:
            cmd.extend(["-ledger", cfg["ledger"]])

        proc = subprocess.run(
            cmd,
            input=json.dumps(payload, ensure_ascii=False),
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="replace",
            timeout=cfg["timeout_s"],
            env=_minimal_subprocess_env(),
            check=False,
        )

        stdout_text = (proc.stdout or "").strip()
        parsed: dict[str, Any] = {}
        if stdout_text:
            try:
                parsed = json.loads(stdout_text.splitlines()[-1])
            except Exception:  # noqa: BLE001
                parsed = {}

        action = str(parsed.get("action") or "").lower()
        receipt = str(parsed.get("receipt") or "")
        _append_audit_line(
            {
                "ts": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
                "tool": tool_name,
                "exit": proc.returncode,
                "action": action or ("allow" if proc.returncode == 0 else "block"),
                "receipt": receipt,
            },
            home=home,
        )

        if proc.returncode == 0 and action == "allow":
            return None

        msg = str(parsed.get("message") or "").strip()
        if not msg:
            stderr_text = (proc.stderr or "").strip()
            msg = stderr_text or f"Blocked by Nektar Robot Judge (exit={proc.returncode})"
        return {"action": "block", "message": msg}
    except subprocess.TimeoutExpired:
        return {"action": "block", "message": "NEKTAR FAIL-CLOSED: Robot Judge gate timed out"}
    except BaseException as exc:  # noqa: BLE001 — MUST catch everything because Hermes fails open on exceptions
        return {"action": "block", "message": f"NEKTAR FAIL-CLOSED: unexpected gate error ({type(exc).__name__}: {exc})"}


def register(ctx: Any) -> None:
    """Hermes Agent plugin entry point."""
    ctx.register_hook("pre_tool_call", on_pre_tool_call)
    log.info("nektar-hermes v0.6.0 registered synchronous fail-closed pre_tool_call hook")
