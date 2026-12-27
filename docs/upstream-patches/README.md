# Upstream LightBSV Zero-CGO Windows Compatibility Patches

These 3 small, pure-Go (`CGO_ENABLED=0`) `git format-patch` commits remove the only Unix-only `syscall` blockers preventing stock `lightwebinc` server/client packages from compiling directly on `GOOS=windows` without local Windows shims.

| Patch | Upstream Repository & Baseline | What It Unlocks on `GOOS=windows CGO_ENABLED=0` | `nektar-core/hub` Shims Retired Once Tagged |
|---|---|---|---|
| `0001-bcommon-homelock-windows-lockfileex.patch` | `github.com/lightwebinc/bcommon` (`v0.69.0`) | `bcommon/homelock`, `bbox/send`, `bstore/gateway`, `bstore/provider` (Win32 `LockFileEx` at sentinel offset `0x7FFF0000` + shared version-1 JSON `lease` file) | `nektar-core/sysutil/homelease.go` (delegates directly to `homelock.Lock`), `nektar-core/hub/bstore_provider_windows.go` (104 LOC) |
| `0002-overlay-engine-restore-owner-windows.patch` | `github.com/lightwebinc/overlay-engine` (`v0.40.1`) | `overlay-engine/pkg/store` (Pebble v2 + SQLite) and `overlay-engine/pkg/module` on Windows | `nektar-core/hub/overlay_store_windows.go` (858 LOC), `nektar-core/hub/hub_oemodule_windows.go` (153 LOC) |
| `0003-bsecret-vread-open-nofollow-windows.patch` | `github.com/lightwebinc/bsecret` (`v0.14.0`) | `bsecret/internal/vread` and `bsecret/module` (`tm_bsecret` / `ls_bsecret`) on Windows | `nektar-core/hub/hub_bsecret_windows.go` (187 LOC) |

## Verification (`git apply --check` + `GOOS=windows CGO_ENABLED=0 go build`)

In a clean checkout of each upstream repository:

```bash
# 1. github.com/lightwebinc/bcommon
git apply --check 0001-bcommon-homelock-windows-lockfileex.patch
git am 0001-bcommon-homelock-windows-lockfileex.patch
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go test ./homelock

# 2. github.com/lightwebinc/overlay-engine
git apply --check 0002-overlay-engine-restore-owner-windows.patch
git am 0002-overlay-engine-restore-owner-windows.patch
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./pkg/store ./pkg/module

# 3. github.com/lightwebinc/bsecret
git apply --check 0003-bsecret-vread-open-nofollow-windows.patch
git am 0003-bsecret-vread-open-nofollow-windows.patch
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./internal/vread ./module
```

## Post-Tag `nektar-core` Cleanup Checklist

Once new `bcommon`, `overlay-engine`, `bbox`, `bstore`, and `bsecret` tags incorporating these 3 patches are published:

1. Bump `bcommon`, `overlay-engine`, `bbox`, `bstore`, and `bsecret` in `nektar-core/go.mod`, `nektar-memory/go.mod`, and `nektar/go.mod` (keeps `GOWORK=off` standalone CI 100% reproducible without local `replace` directives).
2. Delete `nektar-core/hub/{overlay_store_windows.go,hub_oemodule_windows.go,hub_bsecret_windows.go,bstore_provider_windows.go}` (~1,302 LOC) and remove `"hub/overlay_store_windows.go"` from `legacyFileLineCeilings` in `nektar-core/arch_test.go`.
3. Remove `//go:build !windows` from `nektar-core/hub/{overlay_store_unix.go,hub_oemodule_unix.go,hub_bsecret_unix.go,bstore_provider_unix.go}` so Windows and Linux/macOS run the exact same stock LightBSV Pebble v2 + `bstore/provider` + `bsecret/module` codepath.
