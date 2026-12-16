package server

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/backup"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/discovery"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	nwallet "github.com/kryptokrates/nektar-core/wallet"
)

// DoctorToolInput configures optional Mainnet, Hub, strict, and manual legacy-table pruning diagnostics.
type DoctorToolInput struct {
	Mainnet     bool `json:"mainnet,omitempty"`
	Hub         bool `json:"hub,omitempty"`
	Strict      bool `json:"strict,omitempty"`
	PruneLegacy bool `json:"pruneLegacy,omitempty"`
}

type DoctorCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"` // green | amber | red
	Detail string `json:"detail"`
}

type doctorWalletSummary struct {
	network          string
	walletMode       string
	desktopProbe     nwallet.DesktopProbeStatus
	addr             string
	spendable        uint64
	confirmed        uint64
	unproven         uint64
	depthCappedSats  uint64
	depthCappedCount int
	spendableCount   int
	provenFuel       int
	unprovenFuel     int
	maxUnprovenDepth int
}

func doctorWalletCheck(ws doctorWalletSummary, balErr error) (DoctorCheck, string) {
	if ws.walletMode == "client" {
		if ws.desktopProbe.Available {
			return DoctorCheck{
				Name:   "wallet",
				Status: "green",
				Detail: fmt.Sprintf("managed by BSV Desktop BRC-100 (%s · %s) — zero local spending keys", ws.desktopProbe.WireURL, ws.desktopProbe.Network),
			}, ""
		}
		return DoctorCheck{
			Name:   "wallet",
			Status: "red",
			Detail: fmt.Sprintf("BSV Desktop client wallet unreachable on %s", ws.desktopProbe.WireURL),
		}, "Open and unlock BSV Desktop / Metanet Desktop so client custody can sign transactions"
	}
	switch {
	case balErr != nil:
		return DoctorCheck{Name: "wallet", Status: "red", Detail: fmt.Sprintf("wallet balance query failed: %v", balErr)}, ""
	case ws.spendable > 0 && ws.spendableCount >= 2:
		st := "green"
		detail := fmt.Sprintf("%d sats (%d confirmed / %d unproven) across %d UTXO(s); fuel=%d proven/%d unproven; maxUnprovenDepth=%d (%s)",
			ws.spendable, ws.confirmed, ws.unproven, ws.spendableCount, ws.provenFuel, ws.unprovenFuel, ws.maxUnprovenDepth, ws.addr)
		if ws.maxUnprovenDepth >= 15 {
			st = "amber"
			detail += " — unproven chain depth at cap; waiting for block confirmation"
		}
		return DoctorCheck{Name: "wallet", Status: st, Detail: detail}, ""
	case ws.spendable > 0:
		return DoctorCheck{
			Name:   "wallet",
			Status: "amber",
			Detail: fmt.Sprintf("%d sats (%d confirmed / %d unproven) on %d UTXO(s) — fuel=%d proven/%d unproven", ws.spendable, ws.confirmed, ws.unproven, ws.spendableCount, ws.provenFuel, ws.unprovenFuel),
		}, ""
	case ws.depthCappedSats > 0:
		return DoctorCheck{
			Name:   "wallet",
			Status: "amber",
			Detail: fmt.Sprintf("0 spendable now (%d sats across %d UTXO(s) awaiting block confirmation at unproven depth %d at %s)", ws.depthCappedSats, ws.depthCappedCount, ws.maxUnprovenDepth, ws.addr),
		}, "Wait for the next BSV block confirmation to reset unproven chain depth (future spends auto-split change into 4-8 parallel UTXOs)"
	default:
		next := "Fund wallet from BSV Desktop (`nektar wallet fund --from-desktop --sats 10000`) or send BSV to " + ws.addr
		if ws.network == "testnet" {
			next = "Optional: send Testnet BSV to " + ws.addr + " or fund from BSV Desktop (`nektar wallet fund --from-desktop --sats 10000`) — local Memories & Receipts work free at 0 sats"
		}
		return DoctorCheck{Name: "wallet", Status: "amber", Detail: fmt.Sprintf("0 sats at %s", ws.addr)}, next
	}
}

func doctorDesktopCheck(walletMode string, desktopProbe nwallet.DesktopProbeStatus, spendableSats uint64) (DoctorCheck, string) {
	switch {
	case walletMode == "client" && desktopProbe.Available:
		return DoctorCheck{
			Name:   "bsv_desktop",
			Status: "green",
			Detail: fmt.Sprintf("direct BSV Desktop BRC-100 custody active on %s (%s) — zero spending keys in Nektar", desktopProbe.WireURL, desktopProbe.Network),
		}, ""
	case walletMode == "client":
		return DoctorCheck{
			Name:   "bsv_desktop",
			Status: "red",
			Detail: fmt.Sprintf("client custody mode configured but BSV Desktop not reachable on %s", desktopProbe.WireURL),
		}, "Open and unlock BSV Desktop / Metanet Desktop on 127.0.0.1:3321"
	case desktopProbe.Available:
		next := ""
		if spendableSats == 0 {
			next = "Fund from BSV Desktop in 1 click: `nektar wallet fund --from-desktop --sats 10000` (or restart with `nektar up --wallet client`)"
		}
		return DoctorCheck{
			Name:   "bsv_desktop",
			Status: "green",
			Detail: fmt.Sprintf("BSV Desktop detected on %s (%s) — 1-click BRC-29 bridge ready (`nektar wallet fund --from-desktop --sats 10000` | `sweep --to-desktop`, or `--wallet client` for direct custody)", desktopProbe.WireURL, desktopProbe.Network),
		}, next
	default:
		return DoctorCheck{
			Name:   "bsv_desktop",
			Status: "green",
			Detail: "embedded full BRC-100 wallet active (BSV Desktop not detected on 127.0.0.1:3321)",
		}, ""
	}
}

func (tb *Toolbox) doctorPolicyCheck() (DoctorCheck, string) {
	if killSwitchActive(tb.mem) {
		return DoctorCheck{
			Name:   "policy",
			Status: "red",
			Detail: "SpendGuard emergency kill switch is engaged (all outgoing broadcasts halted)",
		}, "Disengage kill switch via POST /v1/automation/kill when ready to resume broadcasts"
	}
	policies, _ := tb.mem.DB().ListOperatorPolicies() //nolint:contextcheck // store.DB has no ctx
	activePols := 0
	for _, p := range policies {
		if p.Active {
			activePols++
		}
	}
	if activePols > 0 {
		return DoctorCheck{Name: "policy", Status: "green", Detail: fmt.Sprintf("%d active operator policy(ies)", activePols)}, ""
	}
	return DoctorCheck{Name: "policy", Status: "green", Detail: "SpendGuard default caps active"}, ""
}

func (tb *Toolbox) doctorNetworkChecks() ([]DoctorCheck, []string, []discovery.WithholdingWarning) {
	var checks []DoctorCheck
	var nextSteps []string
	var hosts []string
	var peers []discovery.PeerInfo
	if tb.disc != nil {
		hosts = tb.disc.ActiveHosts() //nolint:contextcheck // ActiveHosts has no ctx
		peers = tb.disc.Peers()
	}
	if len(hosts) > 0 {
		checks = append(checks, DoctorCheck{Name: "network", Status: "green", Detail: fmt.Sprintf("%d active hub host(s), %d verified peer(s)", len(hosts), len(peers))})
	} else {
		checks = append(checks, DoctorCheck{Name: "network", Status: "amber", Detail: "single-player mode (no hub hosts configured)"})
		nextSteps = append(nextSteps, "Start a local Hub (`nektar hub up`) or join a Hub (`nektar hub join <domain>`)")
	}
	var withholdings []discovery.WithholdingWarning
	if tb.disc != nil {
		withholdings = tb.disc.Withholdings()
		if len(withholdings) > 0 {
			checks = append(checks, DoctorCheck{
				Name:   "host_integrity",
				Status: "amber",
				Detail: fmt.Sprintf("%d host withholding event(s) detected across directory quorum", len(withholdings)),
			})
		}
	}
	return checks, nextSteps, withholdings
}

func (tb *Toolbox) doctorShardIntegrityCheck() (DoctorCheck, bool) {
	reports, iErr := tb.mem.VerifyAllShardsIntegrity() //nolint:contextcheck // VerifyAllShardsIntegrity has no ctx
	if iErr != nil {
		return DoctorCheck{}, false
	}
	for _, r := range reports {
		if !r.OK {
			return DoctorCheck{
				Name:   "shard_integrity",
				Status: "red",
				Detail: fmt.Sprintf("shard %s broken at seq %d: %s", r.Shard, r.BrokenSeq, r.Reason),
			}, true
		}
	}
	return DoctorCheck{
		Name:   "shard_integrity",
		Status: "green",
		Detail: fmt.Sprintf("%d user shard(s) hash-chain verified", len(reports)),
	}, true
}

func (tb *Toolbox) doctorIntegrityChecks() []DoctorCheck {
	var checks []DoctorCheck
	if chk, ok := tb.doctorShardIntegrityCheck(); ok {
		checks = append(checks, chk)
	}
	if openOb, overdueOb, oErr := tb.mem.DB().CountObligations(); oErr == nil { //nolint:contextcheck // store.DB has no ctx
		st := "green"
		if overdueOb > 0 {
			st = "amber"
		}
		checks = append(checks, DoctorCheck{
			Name:   "obligations",
			Status: st,
			Detail: fmt.Sprintf("open=%d overdue=%d surviving obligations", openOb, overdueOb),
		})
	}
	return checks
}

func (tb *Toolbox) doctorAgentCredentialsCheck(ctx context.Context) (DoctorCheck, string, bool) {
	if tb == nil || tb.mem == nil || tb.mem.Chain() == nil || tb.mem.Chain().Network() == "memory" {
		return DoctorCheck{}, "", false
	}
	if d := tb.mem.Chain().DataDir(); d != "" && isUnderTempDir(d) {
		return DoctorCheck{}, "", false
	}
	credsDir := strings.TrimSpace(os.Getenv("NEKTAR_CREDS_DIR"))
	if credsDir == "" {
		home, err := os.UserHomeDir()
		if err != nil || strings.TrimSpace(home) == "" {
			return DoctorCheck{}, "", false
		}
		credsDir = filepath.Join(home, ".config", "nektar", "creds")
	}
	entries, err := os.ReadDir(credsDir)
	if err != nil {
		return DoctorCheck{}, "", false
	}
	signPub, err := tb.mem.Chain().SigningPubKey(ctx)
	if err != nil || signPub == nil {
		return DoctorCheck{}, "", false
	}
	activeIssuer := strings.ToLower(hex.EncodeToString(signPub.Compressed()))
	var checked int
	var stale []string
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(strings.ToLower(ent.Name()), ".cred.json") {
			continue
		}
		raw, rErr := os.ReadFile(filepath.Join(credsDir, ent.Name())) //nolint:gosec // standard operator creds directory
		if rErr != nil {
			continue
		}
		var b struct {
			ServerURL string `json:"serverUrl"`
			KeyRing   *struct {
				IssuerPubHex string `json:"issuerPubHex"`
			} `json:"keyRing"`
		}
		if json.Unmarshal(raw, &b) != nil || b.KeyRing == nil || !core.IsLoopbackEndpointURL(b.ServerURL) {
			continue
		}
		checked++
		if !strings.EqualFold(strings.TrimSpace(b.KeyRing.IssuerPubHex), activeIssuer) {
			stale = append(stale, ent.Name())
		}
	}
	if checked == 0 {
		return DoctorCheck{}, "", false
	}
	if len(stale) > 0 {
		return DoctorCheck{
			Name:   "agent_credentials",
			Status: "amber",
			Detail: fmt.Sprintf("%d/%d local loopback credential(s) have stale issuer pubkey (%s)", len(stale), checked, strings.Join(stale, ", ")),
		}, "Restart `nektar up` (auto-reconciles local loopback agent credentials) or re-issue with `nektar clearance`.", true
	}
	return DoctorCheck{
		Name:   "agent_credentials",
		Status: "green",
		Detail: fmt.Sprintf("%d local loopback credential(s) match active Judge signing key", checked),
	}, "", true
}

type doctorMemorySummary struct {
	shards   []string
	total    int
	anchored int
}

func (tb *Toolbox) doctorMemoryChecks() (doctorMemorySummary, []DoctorCheck, []string) {
	shards, _ := tb.mem.ListUserShards()               //nolint:contextcheck // ListUserShards has no ctx
	total, anchored, _ := tb.mem.DB().CountFragments() //nolint:contextcheck // store.DB has no ctx
	var checks []DoctorCheck
	var steps []string
	if total > 0 {
		checks = append(checks, DoctorCheck{Name: "memory", Status: "green", Detail: fmt.Sprintf("%d fragment(s) across %d shard(s), %d anchored", total, len(shards), anchored)})
	} else {
		checks = append(checks, DoctorCheck{Name: "memory", Status: "amber", Detail: "no user fragments yet"})
		steps = append(steps, "Run `nektar mem commit --memory notes --text \"...\"`")
	}
	return doctorMemorySummary{shards: shards, total: total, anchored: anchored}, checks, steps
}

func (tb *Toolbox) doctorRuntimeAndBackupChecks() ([]DoctorCheck, []string) {
	var checks []DoctorCheck
	var nextSteps []string
	if wd := tb.currentWatchdog(); wd != nil {
		wst := wd.Status()
		clkStatus := "green"
		switch wst.ClockStatus {
		case "warn", "degraded-http-date":
			clkStatus = "amber"
		case "tripped":
			clkStatus = "red"
			nextSteps = append(nextSteps, "Sync your host OS clock (chrony/systemd-timesyncd/w32tm) so local time aligns with witnessed BSV PoW MedianTimePast/tip (NEKTAR_MAX_MTP_DRIFT_MIN, default 150m), then run POST /v1/autonomy/reset.")
		}
		checks = append(checks, DoctorCheck{
			Name:   "clock_skew_guard",
			Status: clkStatus,
			Detail: fmt.Sprintf("status=%s offsetMs=%d server=%s", wst.ClockStatus, wst.ClockOffsetMs, wst.ClockServer),
		})
		brkStatus := "green"
		brkDetail := fmt.Sprintf("breaker=%s slashesInWindow=%d isolatedPeers=%d", wst.SpendBreakerState, wst.SlashEventsWindow, len(wst.IsolatedPeers))
		if wst.SpendPaused {
			brkStatus = "red"
			brkDetail += " pausedReason=" + wst.PausedReason
			nextSteps = append(nextSteps, "Autonomous spend is paused by Watchdog ("+wst.PausedReason+"). Inspect recent deals/clock and reset via POST /v1/autonomy/reset when resolved.")
		} else if len(wst.IsolatedPeers) > 0 || wst.SlashEventsWindow > 0 {
			brkStatus = "amber"
		}
		checks = append(checks, DoctorCheck{Name: "autonomy_watchdog", Status: brkStatus, Detail: brkDetail})
	}
	if bm := tb.currentBackup(); bm != nil {
		bst := bm.Status()
		st := "green"
		detail := fmt.Sprintf("configured=%v target=%s total=%d lastBytes=%d", bst.Configured, bst.Target, bst.TotalBackups, bst.LastSizeBytes)
		switch {
		case !bst.Configured:
			if tb.mem.Chain().Network() == "main" {
				st = "amber"
				nextSteps = append(nextSteps, "Set NEKTAR_BACKUP_DIR or NEKTAR_BACKUP_BSTORE_URL to enable scheduled BRC-42 encrypted SQLite state backups.")
			}
			detail = "disabled (set NEKTAR_BACKUP_DIR or NEKTAR_BACKUP_BSTORE_URL)"
		case bst.LastError != "":
			st = "red"
			detail += " lastError=" + bst.LastError
			nextSteps = append(nextSteps, "Automated encrypted backup failed ("+bst.LastError+"). Run `nektar ops backup now` to verify target credentials/disk space.")
		case bst.LastBackupAt > 0 && bst.IntervalSec > 0 && time.Now().Unix()-bst.LastBackupAt > bst.IntervalSec*2:
			st = "amber"
			detail += fmt.Sprintf(" staleAgeSec=%d", time.Now().Unix()-bst.LastBackupAt)
		}
		checks = append(checks, DoctorCheck{Name: "encrypted_backup", Status: st, Detail: detail})
	}
	if tb.mem != nil && tb.mem.Chain() != nil && tb.mem.Chain().Network() == "main" {
		if strings.TrimSpace(os.Getenv("NEKTAR_OPERATOR_PUBKEY")) == "" {
			checks = append(checks, DoctorCheck{
				Name:   "operator_custody",
				Status: "amber",
				Detail: "NEKTAR_OPERATOR_PUBKEY unset on mainnet (hot node can self-sign policy changes)",
			})
			nextSteps = append(nextSteps, "Set NEKTAR_OPERATOR_PUBKEY=<02/03 66-hex cold operator pubkey> to require off-box cold signatures on mainnet spend policy updates.")
		} else {
			checks = append(checks, DoctorCheck{
				Name:   "operator_custody",
				Status: "green",
				Detail: "NEKTAR_OPERATOR_PUBKEY pinned for cold-key policy enforcement",
			})
		}
	}
	return checks, nextSteps
}

func doctorTrafficLight(verdict string) string {
	switch verdict {
	case "green":
		return "PASS"
	case "amber":
		return "WARN"
	default:
		return "FAIL"
	}
}

func (tb *Toolbox) doctorMainnetAndHubChecks(ctx context.Context, in DoctorToolInput) ([]DoctorCheck, []string) {
	isMain := in.Mainnet || (tb.mem != nil && tb.mem.Chain() != nil && tb.mem.Chain().Mainnet())
	isHub := in.Hub || tb.hubNode != nil
	if !isMain && !isHub && !in.Strict {
		return nil, nil
	}
	var checks []DoctorCheck
	var steps []string
	netName := ""
	dataDir := ""
	if tb.mem != nil && tb.mem.Chain() != nil {
		netName = tb.mem.Chain().Network()
		dataDir = tb.mem.Chain().DataDir()
	}
	if dataDir == "" && tb.hubNode != nil {
		dataDir = tb.hubNode.DataDir()
	}

	if in.Mainnet && netName != "main" {
		checks = append(checks, DoctorCheck{
			Name:   "mainnet_profile",
			Status: "red",
			Detail: fmt.Sprintf("--mainnet pre-flight requested, active network is %q (expected \"main\")", netName),
		})
		steps = append(steps, "Run against mainnet profile (`--network main`).")
	}

	// 1. Secret file ACLs (0600 on Unix / protected NTFS DACL on Windows).
	if dataDir != "" {
		candidates := secretFileCandidates(dataDir)
		checked := 0
		var bad []string
		for _, p := range candidates {
			if _, sErr := os.Stat(p); sErr != nil {
				continue
			}
			checked++
			if err := core.VerifySecretFileACL(p); err != nil {
				bad = append(bad, filepath.Base(p)+": "+err.Error())
			}
		}
		if len(bad) > 0 {
			st := "amber"
			if in.Mainnet || netName == "main" {
				st = "red"
			}
			checks = append(checks, DoctorCheck{
				Name:   "secret_file_acls",
				Status: st,
				Detail: fmt.Sprintf("%d/%d secret file(s) failed strict 0600/ACL check (%s)", len(bad), checked, strings.Join(bad, "; ")),
			})
			steps = append(steps, "Restrict key/wallet permissions to 0600 (Unix `chmod 600`) or owner-only protected NTFS DACL.")
		} else {
			checks = append(checks, DoctorCheck{
				Name:   "secret_file_acls",
				Status: "green",
				Detail: fmt.Sprintf("%d existing secret file(s) verified owner-only (0600/protected ACL)", checked),
			})
		}

		// 2. Disk free capacity (>= 5 GiB & >= 8% recommended, < 1 GiB or < 3% critical).
		if ds, err := core.DiskUsage(dataDir); err == nil {
			st := "green"
			switch {
			case ds.FreeBytes < (1<<30) || (ds.TotalBytes > 0 && ds.AvailRatio < 0.03):
				st = "red"
				steps = append(steps, "Free disk space immediately (< 1 GiB or < 3% free on data mount).")
			case ds.FreeBytes < (5<<30) || (ds.TotalBytes > 0 && ds.AvailRatio < 0.08):
				st = "amber"
				steps = append(steps, "Expand disk volume so at least 5 GiB and 8% remain free for SQLite WAL + bstore.")
			}
			checks = append(checks, DoctorCheck{
				Name:   "disk_space",
				Status: st,
				Detail: fmt.Sprintf("free=%.2f GiB (%.1f%% of %.2f GiB) on %s",
					float64(ds.FreeBytes)/float64(1<<30), ds.AvailRatio*100, float64(ds.TotalBytes)/float64(1<<30), ds.Path),
			})
		}
	}

	// 3. SpendGuard limits.
	if tb.mem != nil && tb.mem.Chain() != nil {
		if sg := tb.mem.Chain().SpendGuard(); sg != nil {
			spentToday, dailyCap, maxFeeTx, txCnt := sg.Stats()
			st := "green"
			detail := fmt.Sprintf("spentToday=%d/%d sats maxFeePerTx=%d sats txCountToday=%d", spentToday, dailyCap, maxFeeTx, txCnt)
			if !isHub && (dailyCap == 0 || maxFeeTx == 0) {
				st = "amber"
				detail += " (zero spend cap — outgoing broadcasts blocked)"
			}
			checks = append(checks, DoctorCheck{Name: "spend_guard", Status: st, Detail: detail})
		}

		// 4. SPV Header freshness & offline consensus clock check.
		if wt := tb.mem.Chain().WitnessedTracker(); wt != nil && netName != "memory" {
			_, _ = wt.CurrentHeight(ctx)
			if age, h, ok := wt.LatestHeaderAge(); ok {
				st := "green"
				if (netName == "main" || netName == "testnet") && age > 2*time.Hour {
					st = "red"
					steps = append(steps, "Witnessed BSV block headers are > 2h stale — verify NEKTAR_HEADERS_SOURCE reachability.")
				}
				checks = append(checks, DoctorCheck{
					Name:   "spv_header_sync",
					Status: st,
					Detail: fmt.Sprintf("tipHeight=%d headerAge=%s", h, age.Round(time.Second)),
				})
			} else if netName == "main" || netName == "testnet" {
				checks = append(checks, DoctorCheck{
					Name:   "spv_header_sync",
					Status: "red",
					Detail: "no verified BSV PoW block headers available from witnessed sources",
				})
				steps = append(steps, "Check outbound HTTPS connectivity to configured NEKTAR_HEADERS_SOURCE witnesses.")
			}
		}
		if tb.currentWatchdog() == nil && netName != "memory" {
			if tipUnix, mtpUnix, cErr := tb.mem.Chain().ConsensusTipTime(ctx); cErr == nil && mtpUnix > 0 {
				now := time.Now()
				mtpTime := time.Unix(int64(mtpUnix), 0)
				tipTime := time.Unix(int64(tipUnix), 0)
				st := "green"
				detail := fmt.Sprintf("mtp=%s tip=%s local=%s", mtpTime.UTC().Format(time.RFC3339), tipTime.UTC().Format(time.RFC3339), now.UTC().Format(time.RFC3339))
				if mtpTime.After(now.Add(25*time.Second)) || now.Sub(tipTime) > 2*time.Hour {
					st = "red"
					steps = append(steps, "Host clock or witnessed BSV tip exceeds 2h safety envelope — sync OS NTP/chrony.")
				}
				checks = append(checks, DoctorCheck{Name: "consensus_clock", Status: st, Detail: detail})
			}
		}

		// 5. Multi-ARC Broadcaster failover readiness.
		if eps := tb.mem.Chain().BroadcasterHealth(); len(eps) > 0 {
			healthy, openCnt := 0, 0
			for _, ep := range eps {
				if ep.BreakerState == "open" {
					openCnt++
				} else if !ep.Degraded {
					healthy++
				}
			}
			st := "green"
			switch {
			case healthy == 0 && (netName == "main" || netName == "testnet"):
				st = "red"
				steps = append(steps, "All configured ARC broadcaster endpoints are degraded/open — check NEKTAR_SETTLE_SPEC and outbound HTTPS.")
			case healthy < 2 && netName == "main":
				st = "amber"
				steps = append(steps, "Configure >= 2 independent ARC vendors in NEKTAR_SETTLE_SPEC (e.g. broadcaster:main) for failover redundancy.")
			}
			checks = append(checks, DoctorCheck{
				Name:   "arc_broadcaster",
				Status: st,
				Detail: fmt.Sprintf("healthy=%d/%d openBreakers=%d", healthy, len(eps), openCnt),
			})
		}

		// 6. Backup freshness check when running offline without attached Backup manager.
		if tb.currentBackup() == nil && (in.Mainnet || netName == "main") {
			bakDir := strings.TrimSpace(os.Getenv("NEKTAR_BACKUP_DIR"))
			bakBstore := strings.TrimSpace(os.Getenv("NEKTAR_BACKUP_BSTORE_URL"))
			if bakDir == "" && bakBstore == "" && tb.mem != nil && tb.mem.DB() != nil {
				if savedCfg, ok := backup.LoadPersistedConfig(tb.mem.DB()); ok {
					bakDir = savedCfg.Dir
				}
			}
			if bakDir == "" && bakBstore == "" {
				checks = append(checks, DoctorCheck{
					Name:   "backup_policy",
					Status: "amber",
					Detail: "NEKTAR_BACKUP_DIR and NEKTAR_BACKUP_BSTORE_URL unset (automated encrypted backups disabled)",
				})
				steps = append(steps, "Configure NEKTAR_BACKUP_DIR or NEKTAR_BACKUP_BSTORE_URL and run `nektar ops backup now` (< 24h age).")
			} else if bakDir != "" {
				entries, _ := os.ReadDir(bakDir)
				var newest time.Time
				for _, e := range entries {
					if !e.IsDir() && strings.HasSuffix(e.Name(), ".nktbak") {
						if fi, iErr := e.Info(); iErr == nil && fi.ModTime().After(newest) {
							newest = fi.ModTime()
						}
					}
				}
				switch {
				case newest.IsZero():
					checks = append(checks, DoctorCheck{Name: "backup_policy", Status: "amber", Detail: "no .nktbak archive found yet in " + bakDir})
					steps = append(steps, "Run `nektar ops backup now` to verify encrypted backup pipeline before mainnet launch.")
				case time.Since(newest) > 24*time.Hour:
					checks = append(checks, DoctorCheck{Name: "backup_policy", Status: "amber", Detail: fmt.Sprintf("latest backup is %s old (> 24h)", time.Since(newest).Round(time.Minute))})
					steps = append(steps, "Latest encrypted backup is > 24h old; run `nektar ops backup now`.")
				default:
					checks = append(checks, DoctorCheck{Name: "backup_policy", Status: "green", Detail: fmt.Sprintf("latest encrypted backup age=%s in %s", time.Since(newest).Round(time.Minute), bakDir)})
				}
			}
		}
	}

	// 7. Hub TLS, GASP peer lag & token isolation checks.
	if isHub {
		pubURL := strings.TrimSpace(os.Getenv("NEKTAR_OVERLAY_ORIGIN"))
		if pubURL == "" {
			pubURL = strings.TrimSpace(os.Getenv("NEKTAR_PUBLIC_URL"))
		}
		tlsStatus := "green"
		tlsDetail := "loopback/local overlay"
		if pubURL != "" {
			if u, uErr := url.Parse(pubURL); uErr != nil || u.Host == "" {
				tlsStatus = "red"
				tlsDetail = "invalid NEKTAR_OVERLAY_ORIGIN/NEKTAR_PUBLIC_URL: " + pubURL
			} else if u.Scheme != "https" && !isLoopbackURL(pubURL) && (in.Mainnet || netName == "main") {
				tlsStatus = "red"
				tlsDetail = "non-HTTPS public Hub origin on mainnet: " + pubURL
				steps = append(steps, "Terminate TLS 1.3 via Caddy/reverse-proxy and set https:// NEKTAR_OVERLAY_ORIGIN.")
			} else {
				tlsDetail = "origin=" + pubURL
			}
		} else if in.Mainnet || netName == "main" {
			tlsStatus = "amber"
			tlsDetail = "NEKTAR_OVERLAY_ORIGIN unset for mainnet Hub"
		}
		checks = append(checks, DoctorCheck{Name: "hub_tls_origin", Status: tlsStatus, Detail: tlsDetail})

		if tb.hubNode != nil {
			lastSync, lagSec, syncErrs, peerCnt := tb.hubNode.GASPSyncMetrics()
			gStatus := "green"
			if !tb.hubNode.Ready() {
				gStatus = "red"
			} else if peerCnt > 0 && lastSync > 0 && lagSec > 600 {
				gStatus = "red"
				steps = append(steps, "GASP peer sync lag > 10m — inspect OVERLAY_GASP_PEERS connectivity.")
			} else if syncErrs > 0 && lastSync == 0 {
				gStatus = "amber"
			}
			checks = append(checks, DoctorCheck{
				Name:   "hub_gasp_sync",
				Status: gStatus,
				Detail: fmt.Sprintf("ready=%v peers=%d lagSec=%d errors=%d sseSubs=%d", tb.hubNode.Ready(), peerCnt, int64(lagSec), syncErrs, tb.hubNode.SSESubscriberCount()),
			})
		}
	}
	return checks, steps
}

func (tb *Toolbox) ExecDoctorWithInput(ctx context.Context, in DoctorToolInput) (map[string]any, error) {
	checks := []DoctorCheck{}
	nextSteps := []string{}
	addStep := func(s string) {
		if s != "" {
			nextSteps = append(nextSteps, s)
		}
	}

	memSum, memChecks, memSteps := tb.doctorMemoryChecks() //nolint:contextcheck // calls non-ctx memory/store helpers
	shards, total, anchored := memSum.shards, memSum.total, memSum.anchored
	checks = append(checks, memChecks...)
	nextSteps = append(nextSteps, memSteps...)

	walletMode := tb.mem.Chain().WalletMode()
	desktopProbe := nwallet.DesktopProbeStatus{WireURL: nwallet.DefaultDesktopWireURL}
	if tb.mem.Chain().Network() != "memory" && !IsContainerEnv() {
		desktopProbe = nwallet.ProbeDesktopWallet(ctx, nwallet.DefaultDesktopWireURL)
	}
	bal, balErr := tb.mem.Chain().Balance(ctx)
	addr, _ := tb.mem.Chain().FundAddress()
	pendingAnchors, _ := tb.mem.DB().CountPendingAnchors()     //nolint:contextcheck // store.DB has no ctx
	unsettledAnchors, _ := tb.mem.DB().CountUnsettledAnchors() //nolint:contextcheck // store.DB has no ctx
	zcSats, zcCount := tb.mem.Chain().ZeroConfExposure()
	wChk, wStep := doctorWalletCheck(doctorWalletSummary{
		network:          tb.mem.Chain().Network(),
		walletMode:       walletMode,
		desktopProbe:     desktopProbe,
		addr:             addr,
		spendable:        bal.SpendableSats,
		confirmed:        bal.ConfirmedSats,
		unproven:         bal.UnprovenSats,
		depthCappedSats:  bal.DepthCappedSats,
		depthCappedCount: bal.DepthCappedCount,
		spendableCount:   bal.SpendableCount,
		provenFuel:       bal.ProvenFuelCount,
		unprovenFuel:     bal.UnprovenFuelCount,
		maxUnprovenDepth: bal.MaxUnprovenDepth,
	}, balErr)
	checks = append(checks, wChk)
	addStep(wStep)

	// Track 7: Inspect (or manually prune with --prune-legacy) orphaned pre-LightBSV GORM bsv_* tables.
	var legacyReport nwallet.LegacyTablesReport
	if walletMode != "client" {
		if in.PruneLegacy {
			var pErr error
			legacyReport, pErr = tb.mem.Chain().PruneLegacyBSVTables(ctx)
			if pErr != nil {
				checks = append(checks, DoctorCheck{
					Name:   "legacy_wallet_tables",
					Status: "red",
					Detail: fmt.Sprintf("legacy bsv_* prune failed safely: %v", pErr),
				})
			} else if legacyReport.Pruned {
				checks = append(checks, DoctorCheck{
					Name:   "legacy_wallet_tables",
					Status: "green",
					Detail: fmt.Sprintf("pruned %d orphaned legacy bsv_* table(s) & ran VACUUM (reclaimed %d bytes; backup=%s)",
						len(legacyReport.TablesDropped), legacyReport.BytesReclaimed, legacyReport.BackupPath),
				})
			} else {
				checks = append(checks, DoctorCheck{
					Name:   "legacy_wallet_tables",
					Status: "green",
					Detail: "0 orphaned legacy bsv_* tables found in wallet.sqlite",
				})
			}
		} else if rep, iErr := tb.mem.Chain().InspectLegacyTables(ctx); iErr == nil {
			legacyReport = rep
			if len(rep.TablesFound) > 0 {
				checks = append(checks, DoctorCheck{
					Name:   "legacy_wallet_tables",
					Status: "amber",
					Detail: fmt.Sprintf("%d orphaned legacy GORM bsv_* table(s) in wallet.sqlite (active wallet_outputs/wallet_txs intact)", len(rep.TablesFound)),
				})
				addStep("Clean up orphaned legacy wallet tables safely (auto-backups wallet.sqlite first): `nektar doctor --prune-legacy`")
			}
		}
	}
	if pendingAnchors > 0 || unsettledAnchors > 0 {
		checks = append(checks, DoctorCheck{
			Name:   "anchors",
			Status: "amber",
			Detail: fmt.Sprintf("%d pending anchor(s), %d broadcast anchor(s) awaiting mined BUMP (settleDepth=%d)", pendingAnchors, unsettledAnchors, tb.mem.Chain().SettleDepth()),
		})
	}

	dChk, dStep := doctorDesktopCheck(walletMode, desktopProbe, bal.SpendableSats)
	checks = append(checks, dChk)
	addStep(dStep)

	pChk, pStep := tb.doctorPolicyCheck() //nolint:contextcheck // calls non-ctx store.DB helper
	checks = append(checks, pChk)
	addStep(pStep)

	netChecks, netSteps, withholdings := tb.doctorNetworkChecks() //nolint:contextcheck // calls non-ctx discovery helpers
	checks = append(checks, netChecks...)
	nextSteps = append(nextSteps, netSteps...)

	checks = append(checks, tb.doctorIntegrityChecks()...) //nolint:contextcheck // calls non-ctx memory/store helpers
	if credChk, credStep, ok := tb.doctorAgentCredentialsCheck(ctx); ok {
		checks = append(checks, credChk)
		addStep(credStep)
	}

	rtChecks, rtSteps := tb.doctorRuntimeAndBackupChecks()
	checks = append(checks, rtChecks...)
	nextSteps = append(nextSteps, rtSteps...)

	mhChecks, mhSteps := tb.doctorMainnetAndHubChecks(ctx, in)
	checks = append(checks, mhChecks...)
	nextSteps = append(nextSteps, mhSteps...)

	overall := "green"
	for _, c := range checks {
		if c.Status == "red" {
			overall = "red"
			break
		}
		if c.Status == "amber" && overall == "green" {
			overall = "amber"
		}
	}
	okVerdict := overall != "red"
	if in.Strict && overall != "green" {
		okVerdict = false
	}
	return map[string]any{
		"ok":                   okVerdict,
		"verdict":              overall,
		"trafficLight":         doctorTrafficLight(overall),
		"strict":               in.Strict,
		"mainnetCheck":         in.Mainnet,
		"hubCheck":             in.Hub,
		"network":              tb.mem.Chain().Network(),
		"walletMode":           walletMode,
		"desktopWallet":        desktopProbe,
		"workflowsAttached":    false,
		"shardNames":           shards,
		"records":              total,
		"anchoredRecords":      anchored,
		"confirmedSats":        bal.ConfirmedSats,
		"unprovenSats":         bal.UnprovenSats,
		"depthCappedSats":      bal.DepthCappedSats,
		"depthCappedCount":     bal.DepthCappedCount,
		"legacyWalletTables":   legacyReport,
		"provenFuelCount":      bal.ProvenFuelCount,
		"unprovenFuelCount":    bal.UnprovenFuelCount,
		"maxUnprovenDepth":     bal.MaxUnprovenDepth,
		"pendingAnchors":       pendingAnchors,
		"unsettledAnchors":     unsettledAnchors,
		"zeroConfExposureSats": zcSats,
		"zeroConfCount":        zcCount,
		"settleDepth":          tb.mem.Chain().SettleDepth(),
		"checks":               checks,
		"withholdings":         withholdings,
		"nextSteps":            nextSteps,
		"hints":                nextSteps,
		"truthNote":            reasoning.TruthNote,
	}, nil
}

// PeersToolInput drives the `peers` discovery & LightBSV Hub join tool across MCP, REST, and CLI.
type PeersToolInput struct {
	Refresh  bool   `json:"refresh,omitempty"`
	JoinHub  string `json:"joinHub,omitempty"`
	LeaveHub string `json:"leaveHub,omitempty"`
}

func (tb *Toolbox) ExecPeers(ctx context.Context, refresh bool) map[string]any {
	res, _ := tb.ExecPeersWithInput(ctx, PeersToolInput{Refresh: refresh})
	return res
}

func (tb *Toolbox) ExecPeersWithInput(ctx context.Context, in PeersToolInput) (map[string]any, error) {
	cc := CallerContextFor(ctx, policy.Principal{})
	var joinedURL string
	var joinedDiscovered []string
	if strings.TrimSpace(in.JoinHub) != "" {
		if cc.FromHTTP && !cc.IsOperator {
			return nil, fmt.Errorf("operator token required to join a Hub over HTTP")
		}
		if tb.disc == nil {
			return nil, fmt.Errorf("discovery service unavailable")
		}
		u, disc, err := tb.disc.JoinHost(ctx, strings.TrimSpace(in.JoinHub))
		if err != nil {
			return nil, err
		}
		joinedURL = u
		joinedDiscovered = disc
		in.Refresh = true
	}
	if strings.TrimSpace(in.LeaveHub) != "" {
		if cc.FromHTTP && !cc.IsOperator {
			return nil, fmt.Errorf("operator token required to leave a Hub over HTTP")
		}
		if tb.disc == nil {
			return nil, fmt.Errorf("discovery service unavailable")
		}
		if err := tb.disc.LeaveHost(strings.TrimSpace(in.LeaveHub)); err != nil { //nolint:contextcheck // LeaveHost has no ctx
			return nil, err
		}
		in.Refresh = true
	}

	var peers []discovery.PeerInfo
	var hosts []string
	var hubs []discovery.HubCatalogEntry
	if tb.disc != nil {
		hosts = tb.disc.ActiveHosts() //nolint:contextcheck // ActiveHosts has no ctx
		if in.Refresh {
			peers, _ = tb.disc.DiscoverPeers(ctx, hosts)
		} else {
			peers = tb.disc.Peers()
			if len(peers) == 0 && len(hosts) > 0 {
				peers, _ = tb.disc.DiscoverPeers(ctx, hosts)
			}
		}
		hubs = tb.disc.ProbeHubCatalog(ctx, in.Refresh)
	}
	out := map[string]any{
		"hosts":    hosts,
		"hubs":     hubs,
		"peers":    peers,
		"bounties": []any{},
	}
	if joinedURL != "" {
		out["joinedHub"] = joinedURL
		out["discoveredHubs"] = joinedDiscovered
	}
	return out, nil
}
