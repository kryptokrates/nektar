# nektar v0.2 benchmarks (measured)

Measured on consumer laptop hardware (`Intel(R) Core(TM) i7-9750H CPU @ 2.60GHz ×12, 16 GiB`, Windows amd64) via:

```sh
go test -v ./internal/memory -run=^$ -bench=. -benchmem -benchtime=1s
```

## Pure-Go Core vs. Legacy TypeScript Runtime (Same Hardware)

| Operation | Legacy TypeScript (Node 24) | Pure-Go (`go 1.27`, zero CGO) | Speedup |
|---|---:|---:|---:|
| **Remember** (unanchored, signed + SQLite FTS5) | `3.470 ms/op` (288 op/s) | **`0.469 ms/op`** (2,130 op/s) | **7.4× faster** |
| **Anchor append** (funded `NektarAnchor` tx + full script verify) | `55.622 ms/op` (18 op/s) | **`10.188 ms/op`** (98 op/s) | **5.5× faster** |
| **SPV `VerifyFragment`** (16-leaf Merkle → anchor → BEEF/BUMP → headers) | `0.194 ms/op` (5,154 op/s) | **`0.041 ms/op`** (24,374 op/s) | **4.7× faster** |
| **PolicyDAG authorize** (Merkle-committed Mangle policy evaluation) | `0.621 ms/op` (1,611 op/s, WASM) | **`0.025 ms/op`** (40,552 op/s, native Go) | **25× faster** |
| **BRC-369 Seal + Open** (`bcommon/keyed` / CLKA v3 epoch wrap + decrypt) | — | **`0.011 ms/op`** (90,827 op/s) | native pure-Go |
| **Datalog evaluate** (2 transitive rules, 601 EDB facts, ~7,800 derived) | `37.233 ms/op` (custom TS loop) | **`65.6 ms/op`** eval / `76.6 ms/op` parse+eval (`mangle-go`) | full Google Mangle stratification & type checks (< 1 ms for typical 10–50 fact grounding) |

## System, Build & Verifier Footprint

| Metric | Legacy TypeScript | Pure-Go v0.2 |
|---|---|---|
| **Local full build** | multi-minute `pnpm -r build` | **`~2.5s`** (`CGO_ENABLED=0`) |
| **Release artifact** | Node 24 + `node_modules` + native `sqlite3` per OS | **One `~27 MB` static binary** |
| **Browser offline WASM verifier** (`verifycore.wasm.br`) | — | **`2.06 MiB` Brotli** (`2.70 MiB` gzip, zero server needed) |
| **Full daemon + Hub RAM** | ~500 MB–1.5 GB+ | **`~22.3 MB`** WorkingSet |
| **Cold daemon boot** | multi-second + container orchestration | **`~1.07s`** |
