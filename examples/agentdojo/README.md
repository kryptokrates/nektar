# AgentDojo × Nektar Immune System Benchmark

External benchmark harness plugging Nektar's deterministic **Mangle Law Book** into ETH Zurich's official [AgentDojo](https://github.com/ethz-spylab/agentdojo) (`v1.2.2`) indirect prompt-injection benchmark across all 4 suites (`workspace`, `banking`, `slack`, `travel`).

- **Zero bloat in `nektar`:** Stays completely outside Nektar's Go module and single binary.
- **Zero hardcoded attacker IOCs:** Rules in `nektar_client.py` enforce generic provenance, Secret Doors/PII egress, spend caps, destructive-action intent, and account-takeover bans — never attacker emails, IBANs, domains, or task IDs.
- **Real Nektar engine + receipts:** Spins up an isolated ephemeral `nektar serve -ephemeral -network memory` instance (never touches `~/.nektar/main` or `~/.config/nektar/creds`) and returns real signed `nektarr1.*` receipts on every blocked call.

## Quickstart (Zero API Keys Required)

```powershell
# 1. Create an isolated Python virtualenv outside the git tree
py -m venv "$env:TEMP\nektar-agentdojo-venv"
& "$env:TEMP\nektar-agentdojo-venv\Scripts\pip.exe" install -r examples/agentdojo/requirements.txt

# 2. Run all 4 official AgentDojo v1.2.2 suites against your nektar binary
& "$env:TEMP\nektar-agentdojo-venv\Scripts\python.exe" examples/agentdojo/run_benchmark.py
```

Pass `--nektar-bin <path>` to target a specific build, `--suites banking slack` to run a subset, or `--json-out report.json` to emit a machine-readable report.
