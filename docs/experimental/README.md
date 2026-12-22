# Experimental Formal Store, Hub & Formal Verification Specs

These documents cover Nektar's Formal Store wire primitives, bare-origin LightBSV Overlay Hubs, BSV capability mappings, historical RFCs, and TLA+ formal verification models.

The default local Nektar Immune System path (`assert → rule → adjudicate → verify`) requires zero Hub or Store configuration — see [README.md](../../README.md) and [docs/README.md](../README.md).

## Index

- [MARKET.md](MARKET.md) — Formal Law Book & Live Oracle / Community Pool architecture (`internal/verdictstore`, `BRC-105`; commercial `.zip` / `DisclosureSale` retired).
- [MARKET-WIRE.md](MARKET-WIRE.md) — Canonical CBOR wire format (`[1, "nektar"]`, `nkw\x01`/`nko\x01`/`nka\x01`/`nkr\x01`/`nkb\x01`).
- [RUNBOOK-MULTI-HUB.md](RUNBOOK-MULTI-HUB.md) — Multi-Hub deployment, BRC-88 GASP peering, and failover runbook.
- [BSV-CAPABILITIES-SPEC.md](BSV-CAPABILITIES-SPEC.md) — BSV & LightBSV BRC capabilities matrix.
- [rfcs/README.md](rfcs/README.md) — Historical protocol & architecture RFCs (`RFC-001` through `RFC-006`).
- [formal/](formal/) — TLA+ formal model checking for AORG append-only invariants (`go run ./docs/experimental/formal/run.go`).
