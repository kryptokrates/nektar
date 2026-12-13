# Experimental Market, Hub & Formal Specs (`--enable-market`)

These documents cover Nektar's universal 3-tier adapter contracts, opt-in manual Memory Pack Store (`nektar serve --enable-market` / `NEKTAR_ENABLE_MARKET=1`), bare-origin LightBSV Overlay Hubs, and TLA+ formal verification models.

The default Nektar product path (**Provable Agent Memory & Execution Traces**: `remember → anchor → prove → verify`) requires zero market or Hub configuration — see [README.md](../../README.md) and [docs/README.md](../README.md).

## Index

- [ADAPTERS.md](ADAPTERS.md) — 3-Tier Universal Agent Hooking (`agenthooks` + `HooksWired` MCP pre-seeding + `nektar wrap`).
- [MARKET.md](MARKET.md) — Opt-in manual `.nkt` Memory Pack trading and spending policies (`nektar market`).
- [MARKET-WIRE.md](MARKET-WIRE.md) — Canonical CBOR wire format (`[1, "nektar"]`, `nkw\x01`/`nko\x01`/`nka\x01`/`nkr\x01`/`nkb\x01`).
- [RUNBOOK-MULTI-HUB.md](RUNBOOK-MULTI-HUB.md) — Multi-Hub deployment, BRC-88 GASP peering, and failover runbook.
- [BSV-CAPABILITIES-SPEC.md](BSV-CAPABILITIES-SPEC.md) — BSV & LightBSV BRC capabilities matrix.
- [rfcs/README.md](rfcs/README.md) — Historical protocol & architecture RFCs (`RFC-001` through `RFC-006`).
- [formal/](formal/) — TLA+ formal model checking for AORG append-only invariants (`go run ./docs/experimental/formal/run.go`).
