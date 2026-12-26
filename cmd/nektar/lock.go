package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kryptokrates/nektar-core/sysutil"
	"github.com/kryptokrates/nektar/internal/server"
)

const HomeLeaseFile = sysutil.HomeLeaseFile

var (
	ErrHomeLeased       = sysutil.ErrHomeLeased
	takeHomeLeaseFlag   atomic.Bool
	identifyCurrentHost = sysutil.DefaultIdentifyHomeLeaseHost
	heldLocksMu         sync.Mutex
	heldLocks           = make(map[string]int)
)

func SetTakeHomeLease(take bool) { takeHomeLeaseFlag.Store(take) }

func ReadHomeLease(home string) (*sysutil.HomeLease, error) { return sysutil.ReadHomeLease(home) }

func currentHomeLeaseOptions() sysutil.HomeLeaseOptions {
	return sysutil.HomeLeaseOptions{
		TakeLease: takeHomeLeaseFlag.Load() || strings.TrimSpace(os.Getenv("NEKTAR_TAKE_LEASE")) == "1",
		HostID:    strings.TrimSpace(os.Getenv("NEKTAR_HOST_ID")),
		Override:  "--take-lease (or NEKTAR_TAKE_LEASE=1)",
		Identify:  identifyCurrentHost,
	}
}

func cleanLockKey(dataDir string) string {
	if abs, err := filepath.Abs(dataDir); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(dataDir)
}

type lockFileRecord struct {
	PID       int    `json:"pid"`
	StartedAt int64  `json:"startedAt"`
	Listen    string `json:"listen,omitempty"`
}

// acquireInstanceLockIfUnheld acquires the OS advisory lock for dataDir unless the current
// process already holds it (e.g., nektar serve / mcp / hub / hook calling openRuntime after locking).
func acquireInstanceLockIfUnheld(dataDir, listenAddr string) (func(), error) {
	if dataDir == "" || dataDir == ":memory:" {
		return func() {}, nil
	}
	key := cleanLockKey(dataDir)
	heldLocksMu.Lock()
	if heldLocks[key] > 0 {
		heldLocksMu.Unlock()
		return func() {}, nil
	}
	heldLocksMu.Unlock()
	return acquireInstanceLock(dataDir, listenAddr)
}

// acquireInstanceLock acquires a kernel-managed non-blocking OS advisory lock (flock / LockFileEx)
// on <dataDir>/instance.lock so concurrent processes cannot race on SQLite/wallet/workflows data,
// and the OS automatically releases the lock on SIGKILL/crash with zero stale-file TOCTOU race.
func acquireInstanceLock(dataDir, listenAddr string) (func(), error) {
	if dataDir == "" || dataDir == ":memory:" {
		return func() {}, nil
	}
	if err := os.MkdirAll(dataDir, 0o750); err != nil {
		return nil, fmt.Errorf("instance.lock mkdir: %w", err)
	}
	lockPath := filepath.Join(dataDir, "instance.lock")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("nektar: open %s: %w", lockPath, err)
	}
	if err := lockFileExclusive(f); err != nil {
		_ = f.Close()
		return nil, describeLockConflict(lockPath, dataDir, err)
	}
	if leaseErr := sysutil.VerifyAndRefreshHomeLease(dataDir, currentHomeLeaseOptions()); leaseErr != nil {
		_ = unlockFileExclusive(f)
		_ = f.Close()
		return nil, leaseErr
	}

	key := cleanLockKey(dataDir)
	heldLocksMu.Lock()
	heldLocks[key]++
	heldLocksMu.Unlock()

	rec := lockFileRecord{
		PID:       os.Getpid(),
		StartedAt: time.Now().Unix(),
		Listen:    listenAddr,
	}
	b, _ := json.MarshalIndent(rec, "", "  ")
	_ = f.Truncate(0)
	_, _ = f.Seek(0, 0)
	_, _ = f.Write(b)
	_ = f.Sync()

	var releaseOnce sync.Once
	return func() {
		releaseOnce.Do(func() {
			heldLocksMu.Lock()
			if heldLocks[key] <= 1 {
				delete(heldLocks, key)
			} else {
				heldLocks[key]--
			}
			heldLocksMu.Unlock()
			_ = unlockFileExclusive(f)
			_ = f.Close()
		})
	}, nil
}

func describeLockConflict(lockPath, dataDir string, lockErr error) error {
	var prev lockFileRecord
	if raw, rErr := os.ReadFile(lockPath); rErr == nil {
		_ = json.Unmarshal(raw, &prev)
	}
	if prev.PID <= 0 {
		prev = readDaemonLockFallback(dataDir)
	}
	if prev.PID > 0 {
		return fmt.Errorf("nektar: another daemon (pid=%d, listen=%s) is already running for %s — connect with `nektar mcp` or `nektar up --open`, or stop it with `nektar down` (pid %d)",
			prev.PID, prev.Listen, dataDir, prev.PID)
	}
	return fmt.Errorf("nektar: another instance already holds %s — connect with `nektar mcp` or `nektar up --open`, or stop it with `nektar down` (%w)", lockPath, lockErr)
}

func readDaemonLockFallback(dataDir string) lockFileRecord {
	raw, err := os.ReadFile(server.DaemonInfoPath(dataDir))
	if err != nil {
		return lockFileRecord{}
	}
	var dInfo server.DaemonInfo
	if json.Unmarshal(raw, &dInfo) != nil || dInfo.PID <= 0 {
		return lockFileRecord{}
	}
	return lockFileRecord{PID: dInfo.PID, Listen: dInfo.URL}
}

// readHeldInstanceLock checks whether another live process currently holds the OS kernel lock on
// <dataDir>/instance.lock even when daemon.json is missing or the HTTP loop is unresponsive.
func readHeldInstanceLock(dataDir string) (lockFileRecord, bool) {
	if dataDir == "" || dataDir == ":memory:" {
		return lockFileRecord{}, false
	}
	lockPath := filepath.Join(dataDir, "instance.lock")
	f, err := os.OpenFile(lockPath, os.O_RDWR, 0o600) //nolint:gosec // local instance.lock
	if err != nil {
		return lockFileRecord{}, false
	}
	if err := lockFileExclusive(f); err == nil {
		_ = unlockFileExclusive(f)
		_ = f.Close()
		return lockFileRecord{}, false
	}
	_ = f.Close()
	var prev lockFileRecord
	if raw, rErr := os.ReadFile(lockPath); rErr == nil { //nolint:gosec // local instance.lock
		_ = json.Unmarshal(raw, &prev)
	}
	if prev.PID <= 0 {
		prev = readDaemonLockFallback(dataDir)
	}
	return prev, prev.PID > 0
}
