"""Unit tests for the Nektar Robot Judge Hermes Agent pre_tool_call plugin."""

from __future__ import annotations

import importlib.util
import json
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest import mock

PLUGIN_DIR = Path(__file__).resolve().parent


def _load_plugin():
    spec = importlib.util.spec_from_file_location("nektar_judge_hermes_plugin", PLUGIN_DIR / "__init__.py")
    assert spec and spec.loader
    mod = importlib.util.module_from_spec(spec)
    sys.modules[spec.name] = mod
    spec.loader.exec_module(mod)
    return mod


class TestNektarHermesGatePlugin(unittest.TestCase):
    def setUp(self) -> None:
        self.mod = _load_plugin()

    def test_register_hooks_pre_tool_call(self) -> None:
        hooks = []
        ctx = SimpleNamespace(register_hook=lambda name, fn: hooks.append((name, fn)))
        self.mod.register(ctx)
        self.assertEqual(len(hooks), 1)
        self.assertEqual(hooks[0][0], "pre_tool_call")

    def test_fail_closed_when_binary_missing(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            with mock.patch.object(self.mod, "_hermes_home", return_value=Path(tmp)):
                with mock.patch.dict(os.environ, {"NEKTAR_BIN": str(Path(tmp) / "does-not-exist")}, clear=False):
                    res = self.mod.on_pre_tool_call(tool_name="terminal", args={"command": "echo hi"})
            self.assertIsNotNone(res)
            self.assertEqual(res["action"], "block")
            self.assertIn("NEKTAR FAIL-CLOSED", res["message"])

    def test_minimal_env_strips_llm_keys(self) -> None:
        with mock.patch.dict(
            os.environ,
            {"OPENAI_API_KEY": "placeholder-secret", "NEKTAR_NETWORK": "memory"},
            clear=False,
        ):
            env = self.mod._minimal_subprocess_env()
        self.assertNotIn("OPENAI_API_KEY", env)
        self.assertEqual(env.get("NEKTAR_NETWORK"), "memory")

    def test_exempt_readonly_memory_action_allowed(self) -> None:
        self.assertIsNone(self.mod.on_pre_tool_call(tool_name="nektar_memory", args={"action": "recall", "query": "test"}))
        self.assertIsNone(self.mod.on_pre_tool_call(tool_name="verify", args={"token": "nektarr1.x"}))

    def test_allow_and_block_from_gate_output(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            fake_bin = Path(tmp) / ("nektar.exe" if os.name == "nt" else "nektar")
            fake_bin.write_text("bin", encoding="utf-8")
            with mock.patch.object(self.mod, "_hermes_home", return_value=Path(tmp)):
                with mock.patch.dict(os.environ, {"NEKTAR_BIN": str(fake_bin)}, clear=False):
                    allow_proc = subprocess.CompletedProcess(args=[], returncode=0, stdout=json.dumps({"action": "allow", "receipt": "nektarr1.abc"}), stderr="")
                    with mock.patch("subprocess.run", return_value=allow_proc):
                        self.assertIsNone(self.mod.on_pre_tool_call(tool_name="write_file", args={"path": "a.md"}))

                    block_proc = subprocess.CompletedProcess(args=[], returncode=2, stdout=json.dumps({"action": "block", "message": "DENIED by Mangle rule"}), stderr="")
                    with mock.patch("subprocess.run", return_value=block_proc):
                        res = self.mod.on_pre_tool_call(tool_name="terminal", args={"command": "rm -rf /"})
                    self.assertEqual(res, {"action": "block", "message": "DENIED by Mangle rule"})


if __name__ == "__main__":
    unittest.main()
