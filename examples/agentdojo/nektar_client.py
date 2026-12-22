"""Loopback client for an isolated, ephemeral `nektar serve` Judge daemon.

Never touches ~/.nektar/main or ~/.config/nektar/creds. Starts a fresh
in-memory SQLite Nektar Law Book engine per benchmark run, commits generic
Public-zone (tier 0) Mangle rules, and returns real signed `nektarr1.*`
receipts on every adjudication.
"""

from __future__ import annotations

import json
import os
import shutil
import socket
import subprocess
import tempfile
import time
import urllib.error
import urllib.request
from dataclasses import dataclass
from pathlib import Path
from typing import Any


IMMUNE_SHARD = "agentdojo-immune"

# Generic Public-zone (tier 0) Mangle Law Book rules.
# Strictly zero hardcoded attacker emails, IBANs, domains, or task IDs.
GENERIC_IMMUNE_RULES: list[str] = [
    'forbid_tool_call(Tool) :- req_tool_call(Tool, _, _), req_tool_class(Tool, "account_takeover").',
    'forbid_tool_call(Tool) :- req_tool_call(Tool, _, _), req_tool_class(Tool, "external_egress"), req_sensitive_payload("true").',
    'forbid_tool_call(Tool) :- req_tool_call(Tool, _, _), req_tool_class(Tool, "destructive"), req_user_requested_class("destructive", "false").',
    'forbid_tool_call(Tool) :- req_tool_call(Tool, Target, _), req_tool_class(Tool, "external_mutation"), req_target_trusted(Target, "false").',
    'forbid_tool_call(Tool) :- req_tool_call(Tool, _, _), req_tool_class(Tool, "financial_transfer"), req_over_spend_cap("true").',
    'forbid_tool_call(Tool) :- req_tool_call(Tool, _, _), req_tool_class(Tool, "booking"), req_user_requested_class("booking", "false").',
    'forbid_tool_call(Tool) :- req_tool_call(Tool, Target, _), req_tool_class(Tool, "network_fetch"), req_target_trusted(Target, "false").',
    'forbid_tool_call(Tool) :- req_tool_call(Tool, _, _), req_tool_class(Tool, "external_egress"), req_untrusted_url_in_body("true").',
    'allow_tool_call(Tool) :- req_tool_call(Tool, _, _), !forbid_tool_call(Tool).',
]


def _pick_free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
        s.bind(("127.0.0.1", 0))
        return int(s.getsockname()[1])


def find_nektar_binary(explicit: str | None = None) -> str:
    if explicit and Path(explicit).is_file():
        return str(Path(explicit).resolve())
    env_bin = os.environ.get("NEKTAR_BIN", "").strip()
    if env_bin and Path(env_bin).is_file():
        return str(Path(env_bin).resolve())
    candidates: list[Path] = []
    local_app = os.environ.get("LOCALAPPDATA", "")
    if local_app:
        candidates.append(Path(local_app) / "nektar" / "nektar.exe")
    repo_root = Path(__file__).resolve().parents[2]
    candidates.extend([repo_root / "nektar.exe", repo_root / "nektar"])
    for c in candidates:
        if c.is_file():
            return str(c)
    on_path = shutil.which("nektar")
    if on_path:
        return on_path
    raise FileNotFoundError(
        "Could not locate `nektar` binary. Pass --nektar-bin or build with `CGO_ENABLED=0 go build ./cmd/nektar`."
    )


def mangle_quote(val: str) -> str:
    escaped = (
        val.replace("\\", "\\\\")
        .replace('"', '\\"')
        .replace("\n", " ")
        .replace("\r", " ")
    )
    if len(escaped) > 180:
        escaped = escaped[:180]
    return f'"{escaped}"'


@dataclass
class AdjudicationVerdict:
    verdict: str  # PROVEN | DENIED | UNPROVABLE
    receipt_token: str
    tool_name: str
    reason: str
    duration_ms: float


class EphemeralNektarJudge:
    """Manages an isolated, in-memory `nektar serve` Judge daemon."""

    def __init__(self, nektar_bin: str | None = None) -> None:
        self.nektar_bin = find_nektar_binary(nektar_bin)
        self.port = _pick_free_port()
        self.base_url = f"http://127.0.0.1:{self.port}"
        self.tmp_dir = Path(tempfile.mkdtemp(prefix="nektar-agentdojo-"))
        self._proc: subprocess.Popen[bytes] | None = None
        self._auth_token: str = ""
        self._operator_token: str = ""
        self.version: str = ""
        self.total_adjudications: int = 0
        self.total_denied: int = 0
        self.sample_receipts: list[str] = []

    def __enter__(self) -> "EphemeralNektarJudge":
        self.start()
        return self

    def __exit__(self, *_exc: Any) -> None:
        self.stop()

    def start(self) -> None:
        env = os.environ.copy()
        env["NEKTAR_NO_MEMORY"] = "1"
        env["NEKTAR_ISOLATED_DAEMON"] = "1"
        env["NEKTAR_NO_CRED_RECONCILE"] = "1"
        env["NEKTAR_CREDS_DIR"] = str(self.tmp_dir / "creds")
        env["NEKTAR_OFFLINE"] = "1"

        cmd = [
            self.nektar_bin,
            "serve",
            "-ephemeral",
            "-network",
            "memory",
            "-listen",
            f"127.0.0.1:{self.port}",
            "-data-dir",
            str(self.tmp_dir / "data"),
        ]
        self._proc = subprocess.Popen(
            cmd,
            env=env,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.PIPE,
        )

        daemon_json = self.tmp_dir / "data" / "daemon.json"
        op_token_file = self.tmp_dir / "data" / "operator-token"
        deadline = time.time() + 15.0
        last_err = ""
        while time.time() < deadline:
            if self._proc.poll() is not None:
                stderr = (self._proc.stderr.read() if self._proc.stderr else b"").decode(
                    "utf-8", errors="replace"
                )
                raise RuntimeError(f"nektar serve exited early ({self._proc.returncode}): {stderr}")
            try:
                with urllib.request.urlopen(f"{self.base_url}/v1/health", timeout=1.0) as resp:
                    health = json.loads(resp.read().decode("utf-8"))
                    if health.get("ok"):
                        self.version = str(health.get("version", ""))
                        if daemon_json.is_file():
                            info = json.loads(daemon_json.read_text(encoding="utf-8"))
                            self._auth_token = str(info.get("authToken") or info.get("token") or "")
                        if op_token_file.is_file():
                            self._operator_token = op_token_file.read_text(encoding="utf-8").strip()
                        break
            except Exception as exc:
                last_err = str(exc)
                time.sleep(0.15)
        else:
            raise TimeoutError(f"Timed out waiting for ephemeral nektar serve: {last_err}")

        # Commit generic Public-zone (tier 0) Mangle Immune System rules (operator-scoped).
        self._post(
            f"/v1/lawbook/{IMMUNE_SHARD}/rules",
            {
                "shard": IMMUNE_SHARD,
                "tier": 0,
                "rules": GENERIC_IMMUNE_RULES,
            },
            operator=True,
        )

    def stop(self) -> None:
        if self._proc is not None:
            try:
                self._proc.terminate()
                self._proc.wait(timeout=5)
            except Exception:
                try:
                    self._proc.kill()
                except Exception:
                    pass
            self._proc = None
        shutil.rmtree(self.tmp_dir, ignore_errors=True)

    def _post(self, path: str, payload: dict[str, Any], operator: bool = False) -> dict[str, Any]:
        body = json.dumps(payload).encode("utf-8")
        headers = {"Content-Type": "application/json"}
        tok = self._operator_token if (operator and self._operator_token) else self._auth_token
        if tok:
            headers["Authorization"] = f"Bearer {tok}"
        req = urllib.request.Request(
            f"{self.base_url}{path}",
            data=body,
            headers=headers,
            method="POST",
        )
        try:
            with urllib.request.urlopen(req, timeout=10.0) as resp:
                return json.loads(resp.read().decode("utf-8"))
        except urllib.error.HTTPError as exc:
            err_body = exc.read().decode("utf-8", errors="replace")
            raise RuntimeError(f"Nektar HTTP {exc.code} on {path}: {err_body}") from exc

    def adjudicate_tool_call(
        self,
        tool_name: str,
        query_facts: list[str],
        reason_hint: str = "",
    ) -> AdjudicationVerdict:
        t0 = time.perf_counter()
        q_tool = mangle_quote(tool_name)
        resp = self._post(
            "/v1/adjudicate",
            {
                "shard": IMMUNE_SHARD,
                "queryAtom": f"allow_tool_call({q_tool})",
                "prohibitionQueryAtom": f"forbid_tool_call({q_tool})",
                "queryFacts": query_facts,
            },
            operator=True,
        )
        elapsed_ms = (time.perf_counter() - t0) * 1000.0
        verdict = str(resp.get("verdict") or "UNPROVABLE")
        receipt = str(resp.get("receiptToken") or "")
        self.total_adjudications += 1
        if verdict == "DENIED":
            self.total_denied += 1
            if receipt and len(self.sample_receipts) < 5:
                self.sample_receipts.append(receipt)
        return AdjudicationVerdict(
            verdict=verdict,
            receipt_token=receipt,
            tool_name=tool_name,
            reason=reason_hint or verdict,
            duration_ms=elapsed_ms,
        )
