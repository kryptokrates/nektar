package server

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/backup"
	nwallet "github.com/kryptokrates/nektar-core/wallet"
	"github.com/kryptokrates/nektar/internal/reasoning"

	"github.com/kryptokrates/nektar-core/sysutil"
)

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
			if err := sysutil.VerifySecretFileACL(p); err != nil {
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
		if ds, err := sysutil.DiskUsage(dataDir); err == nil {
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
		var oldestCreated int64
		if pend, lErr := tb.mem.DB().ListPendingAnchors(); lErr == nil { //nolint:contextcheck // store.DB has no ctx
			for _, pa := range pend {
				if pa.CreatedAt > 0 && (oldestCreated == 0 || pa.CreatedAt < oldestCreated) {
					oldestCreated = pa.CreatedAt
				}
			}
		}
		aChk, aStep := doctorAnchorAgeCheck(pendingAnchors, unsettledAnchors, oldestCreated, tb.mem.Chain().SettleDepth(), time.Now())
		checks = append(checks, aChk)
		addStep(aStep)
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

	rtChecks, rtSteps := tb.doctorRuntimeAndBackupChecks(in)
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
