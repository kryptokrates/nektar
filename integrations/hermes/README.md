# `nektar` Robot Judge Plugin for Hermes Agent

Synchronous, fail-closed `pre_tool_call` safety governor for **Hermes Agent** (`>=0.23.0`), powered by the single pure-Go **[Nektar](https://github.com/kryptokrates/nektar)** Robot Judge binary — zero LLM calls and zero cloud services inside the trust boundary.

## What It Gives Hermes

1. **Synchronous Fail-Closed `pre_tool_call` Gate (`__init__.py` → `nektar gate -client hermes`):**
   - Intercepts tool calls before execution using deterministic Google Mangle + `PolicyDAG` rules, BRC-179 capability pins, BRC-181 signed Spend Policies, BRC-326 failure explanations, and 2-of-2 BSV Spend Vaults.
   - Wraps every exception and timeout in an explicit `{"action": "block", ...}` directive (closing Hermes's default fail-open exception behavior) and strips Hermes's LLM API keys from subprocess environments.
   - Composes cleanly alongside the standalone [`nektar-memory`](https://github.com/kryptokrates/nektar-memory) Hermes `MemoryProvider` plugin (exempting read-only verification/recall actions from recursive gating).
2. **Optional 5-Tool Glass Wall Robot Judge MCP (`setup_mcp.py`):**
   - Registers `nektar` (`assert_fact`, `commit_rule`, `adjudicate`, `verify`, `ledger`) via `hermes mcp add` using pure Python stdlib (zero Node.js required).

## Quick Install

```bash
# 1. Install and enable the Robot Judge pre_tool_call plugin
hermes plugins install kryptokrates/nektar#integrations/hermes --enable

# 2. Register the 5-tool MCP server and create starter ~/.hermes/nektar.json
python3 ~/.hermes/plugins/nektar/setup_mcp.py /path/to/nektar

# 3. Validate against Hermes runtime contracts
hermes plugins doctor nektar
```
