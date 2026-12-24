package server

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/discovery"
	nwallet "github.com/kryptokrates/nektar-core/wallet"
	"github.com/kryptokrates/nektar/internal/ipcutil"

	"github.com/kryptokrates/nektar-core/sysutil"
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
			detail := fmt.Sprintf("shard %s broken at seq %d: %s", r.Shard, r.BrokenSeq, r.Reason)
			if r.AnchorCount == 0 && tb.mem.DB() != nil {
				if fp, ok, gErr := tb.mem.DB().GetKV("leaf_format_fingerprint"); gErr == nil && (!ok || fp != core.LeafFormatFingerprint()) {
					detail += "; pre-cutover unanchored DB detected — back up and reset nektar.sqlite (wallet/identity preserved)"
				}
			}
			return DoctorCheck{
				Name:   "shard_integrity",
				Status: "red",
				Detail: detail,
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
		if json.Unmarshal(raw, &b) != nil || b.KeyRing == nil || !sysutil.IsLoopbackEndpointURL(b.ServerURL) {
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
		checks = append(checks, DoctorCheck{Name: "memory", Status: "amber", Detail: "no Rules fragments yet"})
		steps = append(steps, "Run `nektar assert -shard default -atom 'ready(\"ok\")'`")
	}
	return doctorMemorySummary{shards: shards, total: total, anchored: anchored}, checks, steps
}

func (tb *Toolbox) doctorRuntimeAndBackupChecks(in DoctorToolInput) ([]DoctorCheck, []string) {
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
	isMain := tb.mem != nil && tb.mem.Chain() != nil && tb.mem.Chain().Network() == "main"
	if isMain || len(OperatorKeyEnvProblems()) > 0 {
		chk, step := doctorOperatorCustodyCheck(in)
		checks = append(checks, chk)
		if step != "" {
			nextSteps = append(nextSteps, step)
		}
	}
	checks = append(checks, doctorCustodyIsolationCheck(in))
	return checks, nextSteps
}

// doctorCustodyIsolationCheck honestly distinguishes Personal mode from Hardened §7 mode.
func doctorCustodyIsolationCheck(in DoctorToolInput) DoctorCheck {
	ep, op := strings.TrimSpace(os.Getenv("NEKTAR_SIGNER_ENDPOINT")), strings.TrimSpace(os.Getenv("NEKTAR_OPERATOR_PUBKEY"))
	if strings.EqualFold(strings.TrimSpace(os.Getenv("NEKTAR_CUSTODY_MODE")), "keyless-broker") && ep != "" && op != "" {
		info, err := ipcutil.ProbeSigner(context.Background(), ep)
		if err != nil {
			return DoctorCheck{Name: "custody_isolation", Status: "amber", Detail: fmt.Sprintf("Hardened §7 signer unreachable (%s): %v", ep, err)}
		}
		return DoctorCheck{Name: "custody_isolation", Status: "green", Detail: fmt.Sprintf("Hardened §7 mode (signer live: backend=%s seal=%s peerVerified=%v)", info.CryptoBackend, info.SealKind, info.PeerVerified)}
	}
	st := "green"
	if in.Strict || in.Mainnet || in.Hub {
		st = "amber"
	}
	return DoctorCheck{Name: "custody_isolation", Status: st, Detail: "Personal mode: logical boundary (shared OS user, in-process wallet; kernel_isolated=false) — see deploy/hardened/"}
}

// doctorOperatorCustodyCheck validates the shape of NEKTAR_OPERATOR_PUBKEY / NEKTAR_ALLOWED_AGENT_PUBKEYS
// (red on any malformed or private-key-shaped value) and only warns about a missing cold key when the
// operator asked for server-grade checks (--mainnet, --strict, --hub). A personal laptop passes with a note.
func doctorOperatorCustodyCheck(in DoctorToolInput) (DoctorCheck, string) {
	if problems := OperatorKeyEnvProblems(); len(problems) > 0 {
		return DoctorCheck{Name: "operator_custody", Status: "red", Detail: problems[0]}, problems[0]
	}
	if strings.TrimSpace(os.Getenv("NEKTAR_OPERATOR_PUBKEY")) != "" {
		return DoctorCheck{Name: "operator_custody", Status: "green", Detail: "NEKTAR_OPERATOR_PUBKEY pinned (valid public key) for cold-key policy enforcement"}, ""
	}
	if in.Mainnet || in.Strict || in.Hub {
		return DoctorCheck{Name: "operator_custody", Status: "amber", Detail: "NEKTAR_OPERATOR_PUBKEY unset on mainnet (hot node can self-sign policy changes)"}, "Set NEKTAR_OPERATOR_PUBKEY=<02/03 66-hex cold operator pubkey> to require off-box cold signatures on mainnet spend policy updates."
	}
	return DoctorCheck{Name: "operator_custody", Status: "green", Detail: "cold operator key not set (fine for a personal laptop; required for --mainnet servers)"}, ""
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
