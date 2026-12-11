package e2e_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"
	"github.com/bsv-blockchain/go-sdk/overlay/lookup"
	"github.com/bsv-blockchain/go-sdk/script"
	"github.com/bsv-blockchain/go-sdk/transaction"
	"github.com/bsv-blockchain/go-sdk/transaction/template/p2pkh"
	"github.com/lightwebinc/bbox/boxrec"
	"github.com/lightwebinc/bcommon/carrier"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/discovery"
	"github.com/kryptokrates/nektar/internal/eventbus"
	"github.com/kryptokrates/nektar/internal/hub"
	"github.com/kryptokrates/nektar/internal/market"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/store"
	nwallet "github.com/kryptokrates/nektar/internal/wallet"
)

type mainnetScaleAgent struct {
	name   string
	dir    string
	db     *store.DB
	port   *chain.Port
	mem    *memory.Service
	eng    *market.Engine
	disc   *discovery.Service
	broker *market.Broker
}

type plantedNeedle struct {
	DocIndex int
	Tag      string
	Query    string
	Expected string
	FullLine string
}

var techVocab = []string{
	"merkle", "covenant", "settlement", "quorum", "telemetry", "throughput", "latency", "backpressure",
	"checkpoint", "replication", "partition", "epoch", "cipher", "envelope", "attestation", "verifier",
	"ledger", "anchoring", "snapshot", "derivation", "transcript", "commitment", "digest", "witness",
	"preimage", "outpoint", "broadcast", "mempool", "confirmation", "header", "block", "substrate",
	"scheduler", "pipeline", "allocator", "compaction", "indexing", "journal", "wal", "cursor",
	"subscriber", "publisher", "overlay", "relay", "bounty", "carrier", "postage", "capsule",
	"closure", "bucket", "storage", "retention", "quota", "throttle", "circuit", "breaker",
	"watchdog", "anomaly", "drift", "calibration", "failover", "consensus", "deterministic", "canonical",
	"signature", "identity", "handshake", "session", "credential", "delegation", "revocation", "lattice",
	"clearance", "boundary", "enclave", "vault", "custody", "rotation", "horizon", "window",
	"metric", "histogram", "percentile", "baseline", "variance", "gradient", "vector", "embedding",
	"retrieval", "grounding", "receipt", "bundle", "audit", "compliance", "policy", "predicate",
	"axiom", "ontology", "deductive", "stratified", "datalog", "inference", "citation", "provenance",
	"version", "branch", "delta", "lineage", "ancestor", "topology", "mesh", "cluster",
	"zurich", "frankfurt", "tokyo", "singapore", "virginia", "dublin", "sydney", "osaka",
	"router", "gateway", "proxy", "ingress", "egress", "socket", "stream", "multicast",
	"beacon", "heartbeat", "liveness", "readiness", "probe", "drain", "graceful", "recovery",
	"archive", "backup", "restore", "integrity", "checksum", "parity", "mirror", "replica",
	"shard", "fragment", "corpus", "context", "token", "budget", "metering", "invoice",
	"escrow", "payout", "treasury", "sweep", "satoshi", "fee", "margin", "liquidity",
	"oracle", "sensor", "thermal", "voltage", "rack", "blade", "nvme", "kernel",
	"runtime", "sandbox", "container", "process", "thread", "mutex", "atomic", "channel",
	"buffer", "ring", "queue", "batch", "flush", "sync", "async", "event",
	"handler", "dispatch", "codec", "frame", "schema", "migration", "upgrade", "release",
}

func generateOneMillionTokenCorpus(docCount int) ([]memory.RememberInput, []plantedNeedle, int, int, int) {
	needles := []plantedNeedle{
		{
			DocIndex: 1,
			Tag:      "NEEDLE_ALPHA_0001",
			Query:    "Project Helios quantum-safe key rotation cadence K-901",
			Expected: "72 hours",
			FullLine: "NEEDLE_ALPHA_0001: Project Helios quantum-safe key rotation cadence is strictly 72 hours under policy K-901.",
		},
		{
			DocIndex: 500,
			Tag:      "NEEDLE_QUARTER_0500",
			Query:    "Frankfurt relay cluster ceiling FRK-88",
			Expected: "48500 envelopes",
			FullLine: "NEEDLE_QUARTER_0500: Frankfurt relay cluster ceiling is 48500 envelopes per minute under spec FRK-88.",
		},
		{
			DocIndex: 1000,
			Tag:      "NEEDLE_MID_1000",
			Query:    "Zurich vault thermal cutoff threshold ZRH-44",
			Expected: "18.4 Celsius",
			FullLine: "NEEDLE_MID_1000: Zurich vault thermal cutoff threshold is 18.4 Celsius verified by sensor ZRH-44.",
		},
		{
			DocIndex: 1500,
			Tag:      "NEEDLE_THREEQ_1500",
			Query:    "Singapore cold-storage audit cadence SGP-77",
			Expected: "14 days",
			FullLine: "NEEDLE_THREEQ_1500: Singapore cold-storage audit cadence is 14 days enforced by protocol SGP-77.",
		},
		{
			DocIndex: docCount,
			Tag:      "NEEDLE_OMEGA_2000",
			Query:    "Mainnet settlement quorum HSM signers directive M-2026",
			Expected: "3-of-5 HSM signers",
			FullLine: "NEEDLE_OMEGA_2000: Mainnet settlement quorum requires 3-of-5 HSM signers under directive M-2026.",
		},
	}
	needleByDoc := make(map[int]plantedNeedle, len(needles))
	for _, nd := range needles {
		needleByDoc[nd.DocIndex] = nd
	}

	inputs := make([]memory.RememberInput, 0, docCount)
	totalWords := 0
	totalChars := 0
	vLen := uint64(len(techVocab))

	for i := 1; i <= docCount; i++ {
		var sb strings.Builder
		sb.Grow(3200)
		// Deterministic high-entropy prose so zstd produces a realistic multi-MB capsule
		// (exercising Hub bstore volumetric CHIRP spill rather than collapsing boilerplate).
		seed := sha256.Sum256([]byte(fmt.Sprintf("nektar-1m-mainnet-doc-%06d", i)))
		state := binary.LittleEndian.Uint64(seed[:8])
		state2 := binary.LittleEndian.Uint64(seed[8:16])
		nextU64 := func() uint64 {
			state ^= state << 13
			state ^= state >> 7
			state ^= state << 17
			state2 = state2*6364136223846793005 + 1442695040888963407
			return state ^ state2
		}

		fmt.Fprintf(&sb, "# Operations Dossier %04d (digest:%x)\n\n", i, seed[:6])
		if nd, ok := needleByDoc[i]; ok {
			sb.WriteString(nd.FullLine)
			sb.WriteString("\n\n")
		}
		// ~395 words per document -> ~525 word-tokens & ~660 char-tokens per doc -> >1,050,000 tokens across 2,000 docs!
		for para := range 4 {
			fmt.Fprintf(&sb, "Section %d.%d: ", i, para+1)
			for w := range 96 {
				u := nextU64()
				word := techVocab[u%vLen]
				if w%19 == 0 {
					// Mix in unique per-doc identifiers & measurements for realistic entropy.
					fmt.Fprintf(&sb, "%s-%04x ", word, uint16(u>>16))
				} else if w%12 == 11 {
					sb.WriteString(word)
					sb.WriteString(". ")
				} else {
					sb.WriteString(word)
					sb.WriteByte(' ')
				}
			}
			sb.WriteString("\n\n")
		}

		text := sb.String()
		words := len(strings.Fields(text))
		totalWords += words
		totalChars += len(text)
		inputs = append(inputs, memory.RememberInput{
			Path:   fmt.Sprintf("corpus/doc-%04d.md", i),
			Source: "agent-a",
			Level:  0, // Shareable L0 across all 3 agents
			Text:   text,
		})
	}
	// Standard LLM token estimators: ~1.33 tokens/word (OpenAI/Claude English prose) and ~4 chars/token.
	estWordTokens := (totalWords * 4) / 3
	estCharTokens := totalChars / 4
	estTokens := min(estWordTokens, estCharTokens)
	return inputs, needles, totalWords, totalChars, estTokens
}

func resolveLiveMainnetTreasuryDir(t *testing.T) string {
	t.Helper()
	if d := strings.TrimSpace(os.Getenv("NEKTAR_MAINNET_TREASURY_DIR")); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("UserHomeDir: %v", err)
	}
	return filepath.Join(home, ".nektar", "main")
}

// TestLiveMainnet1MillionTokensThreeAgentsAndHubRevenue exercises Nektar at 1,000,000+ token context scale
// on LIVE BSV Mainnet with 3 isolated agents (`Agent A`, `Agent B`, `Agent C`) synchronized through a
// Monetized Mainnet Hub (`MinRelayFeeSats=200` Rúnar `NektarRelayBounty` + `termsroute` `history=25` + `bstore` CHIRP):
//
//  1. 1,000,000+ Token Context Ingest & Single-TX Mainnet Anchor on Agent A (`RememberBatch` + 1 `NektarAnchor` tx).
//  2. Hub Monetization Gate Checks: unpaid `bbox` fails closed with HTTP 402 `relay_fee_required`;
//     `GET /ls_nektar/terms` advertises `history=25` and unpaid `history` `/lookup` fails naming `/ls_nektar/terms`.
//  3. 3-Agent Sync via Monetized Mainnet Hub:
//     - Agent A shares the 1M-token memory with Agent B & Agent C over paid `bbox` (`NektarRelayBounty` 200 sats/hop)
//       and spills the encrypted multi-MB `.nkt` Capsule to Hub `bstore` CHIRP (`0` plaintext bytes on Hub!).
//     - Agent B & Agent C drain `bbox` (emitting `bbr\x01` receipts that trigger real BSV Mainnet
//       `NektarRelayBounty.Claim` sweeps into the Hub's wallet!) and download + import all 1,000,000+ tokens.
//     - Strict 3-tier privacy: Agent A's L25 (`My AI Apps`) and L80 (`Only Me`) notes NEVER leave Agent A.
//     - Needle-in-a-haystack `Recall` + `GroundedAnswer` + offline `VerifyAuditBundle` across token #500, #500k, and #1M.
//  4. Live Incremental Delta Sync (Doc #2001): Agent A commits 1 new fact, anchors on Mainnet, pushes a tiny
//     inline `blogs` delta (<20 KiB, NOT re-uploading 1M tokens!) -> both Agent B & Agent C converge;
//     Agent B also shares back to Agent A (3rd paid Mainnet `NektarRelayBounty` hop + bidirectional sync!).
//  5. Hub Mainnet Revenue Verification & Bounded Sweep-Back:
//     - Asserts `RelayBountyStats().Claimed >= 3`, `ClaimErrors == 0`, real Mainnet claim TXIDs,
//       and `hubEndSats > hubStartSats` (net positive real BSV Mainnet revenue after miner fees!).
//     - Sweeps all unused sats from all 4 ephemeral Mainnet nodes back to `~/.nektar/main` in `t.Cleanup`.
func TestLiveMainnet1MillionTokensThreeAgentsAndHubRevenue(t *testing.T) {
	if testing.Short() || os.Getenv("NEKTAR_LIVE_MAINNET_1M") != "1" {
		t.Skip("skipping live Mainnet 1M-token 3-agent + Hub revenue E2E (set NEKTAR_LIVE_MAINNET_1M=1 to run)")
	}
	t.Setenv("NEKTAR_ALLOW_LOCAL_PEERS", "1")

	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Minute)
	defer cancel()

	treasuryDir := resolveLiveMainnetTreasuryDir(t)
	recoveryDir := filepath.Join(treasuryDir, "mainnet-1m-recovery", time.Now().UTC().Format("20060102-150405"))
	if err := os.MkdirAll(recoveryDir, 0o700); err != nil {
		t.Fatalf("mkdir recoveryDir: %v", err)
	}

	treasury, err := chain.Open(ctx, chain.Config{
		Network:       "main",
		DataDir:       treasuryDir,
		WalletProfile: "throughput",
		SpendGuard: core.SpendGuardOpts{
			MaxFeeSatsPerTx: 25_000,
			MaxSpendSatsDay: 200_000, // strictly bounded safety cap (treasury holds ~7.6k sats total)
		},
	})
	if err != nil {
		t.Fatalf("open Mainnet treasury (%s): %v (stop local 'nektar serve' first if wallet.sqlite is locked)", treasuryDir, err)
	}
	defer func() { _ = treasury.Close() }()

	_, _ = treasury.SyncFull(ctx)
	startHeight, _ := treasury.Tracker().CurrentHeight(ctx)
	treasuryAddr, err := treasury.FundAddress()
	if err != nil {
		t.Fatalf("treasury.FundAddress: %v", err)
	}
	treasuryStartBal := treasury.BalanceSats()
	if treasuryStartBal < 7_000 {
		t.Fatalf("insufficient Mainnet treasury balance on %s: have %d sats, need >= 7,000", treasuryAddr, treasuryStartBal)
	}
	t.Logf("[Mainnet 1M Setup] tip=%d treasury=%s balance=%d sats", startHeight, treasuryAddr, treasuryStartBal)

	var (
		treasuryMu  sync.Mutex
		grossFunded atomic.Uint64
		sweptBack   atomic.Uint64
	)
	runTag := t3RandHex(4)
	shardName := "ctx-1m-" + runTag
	// Reuse the deterministic test office & blogs stream so persisted agents keep their block-confirmed
	// bb\x02 + bl\x02 carrier trees across runs (zero block wait on repeat runs!).
	const (
		office      = "nektar_psxzlyvska"
		blogsStream = "nektar_dsoswnzwnc"
	)
	persistRoot := filepath.Join(treasuryDir, "mainnet-1m-agents")

	fundNodeFromTreasury := func(name string, port *chain.Port, targetBal uint64, fanWay int) {
		curBal := port.BalanceSats()
		if curBal >= targetBal {
			return
		}
		fundSats := targetBal - curBal
		if fundSats < 1_000 {
			fundSats = 1_000
		}
		dstAddr, fErr := port.FundAddress()
		if fErr != nil {
			t.Fatalf("%s FundAddress: %v", name, fErr)
		}
		treasuryMu.Lock()
		var fundTx *transaction.Transaction
		if dst, aErr := script.NewAddressFromString(dstAddr); aErr == nil && fanWay > 1 && fundSats >= uint64(fanWay)*500 {
			if lock, lErr := p2pkh.Lock(dst); lErr == nil {
				chunk := fundSats / uint64(fanWay)
				outs := make([]*transaction.TransactionOutput, fanWay)
				for k := range fanWay - 1 {
					outs[k] = &transaction.TransactionOutput{Satoshis: chunk, LockingScript: lock}
				}
				outs[fanWay-1] = &transaction.TransactionOutput{Satoshis: fundSats - chunk*uint64(fanWay-1), LockingScript: lock}
				if tx, fee, spend, bErr := treasury.BuildFundedTx(ctx, outs); bErr == nil {
					if _, brErr := treasury.Broadcast(ctx, tx, fee, spend); brErr == nil {
						fundTx = tx
					}
				}
			}
		}
		if fundTx == nil {
			var sErr error
			fundTx, _, sErr = treasury.SendToAddress(ctx, dstAddr, fundSats)
			if sErr != nil {
				treasuryMu.Unlock()
				t.Fatalf("fund %s (%d sats): %v", name, fundSats, sErr)
			}
		}
		treasuryMu.Unlock()
		grossFunded.Add(fundSats)
		t.Logf("[Mainnet 1M Fund] %s funded %d sats (%d-way) txid=%s", name, fundSats, fanWay, fundTx.TxID().String())

		if ab, aErr := nwallet.SafeAtomicBEEF(fundTx); aErr == nil && len(ab) > 0 {
			if _, iErr := port.ImportBEEF(ctx, ab); iErr != nil {
				_, _ = port.AdoptReceived(ctx, fundTx)
			}
		} else {
			_, _ = port.AdoptReceived(ctx, fundTx)
		}
	}

	sweepNodeToTreasury := func(name string, port *chain.Port) {
		if port == nil {
			return
		}
		swCtx, swCancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer swCancel()
		bal := port.BalanceSats()
		if bal < 300 {
			return
		}
		res, sErr := port.Sweep(swCtx, nwallet.SweepArgs{
			ToAddress:     treasuryAddr,
			Description:   "mainnet-1m sweep back from " + name,
			OverrideGuard: true,
		})
		if sErr != nil {
			t.Logf("[Mainnet 1M Sweep] %s (bal=%d sats) sweep skipped/err: %v", name, bal, sErr)
			return
		}
		if res != nil && res.SweptSats > 0 {
			sweptBack.Add(res.SweptSats)
			t.Logf("[Mainnet 1M Sweep] %s swept %d sats back to %s (txs=%v)", name, res.SweptSats, treasuryAddr, res.TxIDs)
		}
	}

	// =========================================================================
	// 1. Start Monetized LIVE Mainnet Hub (NektarRelayBounty=200 + TermsRoute=25 + bstore CHIRP)
	// =========================================================================
	hubDir := filepath.Join(t.TempDir(), "monetized-mainnet-hub")
	hubPort, err := chain.Open(ctx, chain.Config{
		Network:                  "main",
		DataDir:                  filepath.Join(hubDir, "wallet"),
		WalletProfile:            "throughput",
		TestTracker:              treasury.Tracker(),
		ZeroConfMaxSats:          2_000,
		ZeroConfMaxAggregateSats: 50_000,
		SpendGuard: core.SpendGuardOpts{
			StatePath:       filepath.Join(hubDir, "spend-guard.json"),
			MaxFeeSatsPerTx: 10_000,
			MaxSpendSatsDay: 20_000,
		},
	})
	if err != nil {
		t.Fatalf("hub chain.Open: %v", err)
	}
	t.Cleanup(func() {
		sweepNodeToTreasury("monetized-hub", hubPort)
		_ = hubPort.Close()
	})
	if idBytes, rErr := os.ReadFile(filepath.Join(hubDir, "wallet", "identity.json")); rErr == nil {
		_ = os.WriteFile(filepath.Join(recoveryDir, "hub-identity.json"), idBytes, 0o600)
	}
	fundNodeFromTreasury("monetized-hub", hubPort, 1_000, 2)

	hubPayoutPKH, err := hubPort.FundPKH(ctx)
	if err != nil {
		t.Fatalf("hub FundPKH: %v", err)
	}

	// Reserve free ports for main Hub HTTP + termsroute.Front (`NEKTAR_LISTEN`).
	hubLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen hub: %v", err)
	}
	hubURL := "http://" + hubLn.Addr().String()

	termsLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen termsroute: %v", err)
	}
	termsAddr := termsLn.Addr().String()
	_ = termsLn.Close()
	termsOrigin := "http://" + termsAddr

	payeeKey, _ := ec.NewPrivateKey()
	payeeHex := hex.EncodeToString(payeeKey.Serialize())

	var (
		claimMu    sync.Mutex
		claimTxIDs []string
		claimSats  []uint64
	)
	const hopFeeSats = uint64(200) // 200 sats/hop -> after ~89 sat Mainnet miner fee, Hub nets +111 sats real profit per hop!

	hubEnv := map[string]string{
		"BBOX_OFFICES":       office,
		"BLOGS_STREAMS":      blogsStream + "=open",
		"NEKTAR_LISTEN":      termsAddr,
		"NEKTAR_PRICES":      "history=25",
		"NEKTAR_PAYEE_KEY":   payeeHex,
		"NEKTAR_HEADERS_URL": "https://overlay.nektar.run",
	}
	hubNode, err := hub.NewNode(hub.Config{
		Network:         "main",
		DataDir:         filepath.Join(hubDir, "overlay_host"),
		ChainTracker:    treasury.Tracker(),
		Wallet:          hubPort.WalletInterface(),
		EnableFinger:    true,
		EnableBbox:      true,
		EnableBlogs:     true,
		EnableBstore:    true,
		GASPInterval:    0,
		MinRelayFeeSats: hopFeeSats,
		RelayPayoutPKH:  hubPayoutPKH,
		RelayBroadcaster: func(bCtx context.Context, claimTx *transaction.Transaction, claimedSats uint64) error {
			txid, cErr := hubPort.SubmitCovenantTx(bCtx, claimTx)
			if cErr != nil {
				return cErr
			}
			_, _ = hubPort.AdoptReceived(bCtx, claimTx)
			claimMu.Lock()
			claimTxIDs = append(claimTxIDs, txid)
			claimSats = append(claimSats, claimedSats)
			claimMu.Unlock()
			t.Logf("[Hub Mainnet Revenue] NektarRelayBounty.Claim mined/broadcast! txid=%s netPayout=%d sats (txBytes=%d)",
				txid, claimedSats, len(claimTx.Bytes()))
			return nil
		},
		Getenv: func(k string) string { return hubEnv[k] },
	})
	if err != nil {
		t.Fatalf("hub.NewNode(main): %v", err)
	}
	hubSrv := &http.Server{Handler: hubNode.Handler()}
	go func() { _ = hubSrv.Serve(hubLn) }()
	t.Cleanup(func() {
		_ = hubSrv.Close()
		_ = hubNode.Close()
	})
	t.Logf("[Mainnet 1M Hub] LIVE on %s (termsroute=%s, office=%s, minRelayFee=%d sats, hubWallet=%d sats)",
		hubURL, termsOrigin, office, hopFeeSats, hubPort.BalanceSats())

	// =========================================================================
	// 2. Open & Fund 3 Isolated Mainnet Agents (`Agent A`, `Agent B`, `Agent C`)
	// =========================================================================
	openAgent := func(name string, targetBal uint64, fanWay int) *mainnetScaleAgent {
		dir := filepath.Join(persistRoot, name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("%s mkdir: %v", name, err)
		}
		// Keep nektar.sqlite so block-confirmed bb\x02 + bl\x02 carrier trees persist across runs;
		// each run uses a fresh unique shardName ("ctx-1m-" + runTag) so fragment counts are always exact!

		db, oErr := store.Open(filepath.Join(dir, "nektar.sqlite"))
		if oErr != nil {
			t.Fatalf("%s store.Open: %v", name, oErr)
		}
		t.Cleanup(func() { _ = db.Close() })

		port, pErr := chain.Open(ctx, chain.Config{
			Network:                  "main",
			DataDir:                  dir,
			WalletProfile:            "throughput",
			TestTracker:              treasury.Tracker(),
			ZeroConfMaxSats:          2_000,
			ZeroConfMaxAggregateSats: 50_000,
			SpendGuard: core.SpendGuardOpts{
				StatePath:       filepath.Join(dir, "spend-guard.json"),
				MaxFeeSatsPerTx: 15_000,
				MaxSpendSatsDay: 100_000,
			},
		})
		if pErr != nil {
			t.Fatalf("%s chain.Open: %v", name, pErr)
		}
		t.Cleanup(func() {
			sweepNodeToTreasury(name, port)
			_ = port.Close()
		})
		_, _ = port.SyncFull(ctx)

		// Reset only the ephemeral Hub's blogs stream sequence state (keeping block-confirmed
		// blogs_sync_postage_v1:* carrier trees intact!) so fresh ephemeral Hubs start at seq=1.
		_ = db.SetJSON("blogs_sync_state_v1:"+blogsStream+":"+strings.ToLower(port.IdentityPubHex()), struct{}{})

		if idBytes, rErr := os.ReadFile(filepath.Join(dir, "wallet", "identity.json")); rErr == nil {
			_ = os.WriteFile(filepath.Join(recoveryDir, name+"-identity.json"), idBytes, 0o600)
		}
		fundNodeFromTreasury(name, port, targetBal, fanWay)

		objs, bErr := bstack.OpenNativeBackendStore(filepath.Join(dir, "chirp"), "")
		if bErr != nil {
			t.Fatalf("%s chirp store: %v", name, bErr)
		}
		bus := eventbus.New()
		mem, mErr := memory.New(db, port, bstack.NewGroupRegistry(), objs, memory.Config{})
		if mErr != nil {
			t.Fatalf("%s memory.New: %v", name, mErr)
		}
		mem.SetEventBus(bus)
		t.Cleanup(func() { _ = mem.Close() })

		pol := market.DefaultPolicy()
		pol.ZeroConfMaxSats = 2_000
		pol.ZeroConfMaxAggregateSats = 50_000
		eng := market.NewEngine(mem, pol)
		t.Cleanup(func() { _ = eng.CloseWorkflows() })

		disc := discovery.New(mem, []string{hubURL}, nil)
		disc.SetHubFeePolicy(
			func(_ string, sats uint64) error {
				if sats > 1_000 {
					return fmt.Errorf("hub fee %d exceeds 1000-sat safety cap", sats)
				}
				return nil
			},
			func(sats uint64) {
				t.Logf("[Hub Fee Paid] %s approved & paid %d sats to Hub", name, sats)
			},
		)
		br := market.NewBroker(mem, eng, disc, market.BrokerConfig{
			Handle:         name,
			BboxOffice:     office,
			CollectTimeout: 10 * time.Second,
			GraceTimeout:   300 * time.Millisecond,
		})
		eng.SetBroker(br)
		t.Cleanup(market.AttachTestWorkflows(br))
		br.Start(ctx)
		t.Cleanup(br.Stop)
		br.WarmPostageTrees(ctx)

		return &mainnetScaleAgent{
			name: name, dir: dir, db: db, port: port,
			mem: mem, eng: eng, disc: disc, broker: br,
		}
	}

	agentA := openAgent("agent-a", 2_500, 4)
	agentB := openAgent("agent-b", 1_500, 3)
	agentC := openAgent("agent-c", 1_500, 3)
	agents := []*mainnetScaleAgent{agentA, agentB, agentC}

	for _, ag := range agents {
		if !ag.broker.WaitConnected(ctx, 1, 15*time.Second) {
			t.Fatalf("%s failed to connect SSE to Monetized Mainnet Hub %s", ag.name, hubURL)
		}
		// Kick off bb\x02 + bl\x02 carrier tree funding immediately so all 3 agents confirm in the very next Mainnet block!
		ag.broker.EnsureLivePostageSlots(ctx, 8)
		t.Logf("[Mainnet 1M Agent] %s ready behind NAT (pub=%s bal=%d sats)", ag.name, ag.port.IdentityPubHex()[:14], ag.port.BalanceSats())
	}

	// =========================================================================
	// PHASE 1: 1,000,000+ Token Context Ingest & 1-TX Mainnet Anchor on Agent A
	// (Runs immediately while carrier trees await their 1 Mainnet block!)
	// =========================================================================
	const corpusDocs = 2000
	genStart := time.Now()
	corpusInputs, needles, totalWords, totalChars, estTokens := generateOneMillionTokenCorpus(corpusDocs)
	for i := range corpusInputs {
		corpusInputs[i].Shard = shardName
	}
	if estTokens < 1_000_000 {
		t.Fatalf("generated corpus too small: estTokens=%d words=%d chars=%d (want >= 1,000,000)", estTokens, totalWords, totalChars)
	}
	t.Logf("[Phase 1] Generated %d docs: words=%d chars=%d rawMB=%.2f estTokens=%d (%s)",
		len(corpusInputs), totalWords, totalChars, float64(totalChars)/(1024*1024), estTokens, time.Since(genStart).Round(time.Millisecond))

	ingestStart := time.Now()
	const batchSize = 200
	for start := 0; start < len(corpusInputs); start += batchSize {
		end := min(start+batchSize, len(corpusInputs))
		if _, err := agentA.mem.RememberBatch(ctx, corpusInputs[start:end]); err != nil {
			t.Fatalf("Agent A RememberBatch[%d:%d]: %v", start, end, err)
		}
	}
	// Add L25 (`My AI Apps`) and L80 (`Only Me`) secrets in the same Memory to prove 3-tier isolation at 1M-token scale!
	const secretL25 = "PRIVATE_L25_LOCAL_ONLY: Agent A internal prompt heuristic 941-beta."
	const secretL80 = "SECRET_L80_ONLY_ME: Treasury cold-storage passphrase shard XK-9988."
	if _, err := agentA.mem.Remember(ctx, memory.RememberInput{
		Shard: shardName, Path: "private/ai-rule.md", Source: "dock:codex", Level: 25, Text: secretL25,
	}); err != nil {
		t.Fatalf("Agent A Remember L25: %v", err)
	}
	if _, err := agentA.mem.Remember(ctx, memory.RememberInput{
		Shard: shardName, Path: "private/vault.__only_me_0", Class: "only-me-vault", Source: "owner", Level: 80, Text: secretL80,
	}); err != nil {
		t.Fatalf("Agent A Remember L80: %v", err)
	}
	ingestDur := time.Since(ingestStart)
	tokPerSec := float64(estTokens) / ingestDur.Seconds()
	var dbSizeBytes int64
	if st, sErr := os.Stat(filepath.Join(agentA.dir, "nektar.sqlite")); sErr == nil {
		dbSizeBytes = st.Size()
	}
	t.Logf("[Phase 1] Agent A ingested %d fragments (%d+ tokens) in %s (%.0f tok/s, SQLite=%.2f MiB)",
		corpusDocs+2, estTokens, ingestDur.Round(time.Millisecond), tokPerSec, float64(dbSizeBytes)/(1024*1024))

	balBeforeAnchor := agentA.port.BalanceSats()
	anchorStart := time.Now()
	anc1, err := agentA.mem.AnchorShard(ctx, shardName)
	if err != nil {
		t.Fatalf("Agent A AnchorShard(1M tokens) on Mainnet: %v", err)
	}
	anchorFeeSats := balBeforeAnchor - agentA.port.BalanceSats()
	t.Logf("[Phase 1] Anchored ALL %d+ tokens in 1 SINGLE BSV Mainnet TX! txid=%s root=%s cost=%d sats elapsed=%s",
		estTokens, anc1.TxID, anc1.RootHex[:16], anchorFeeSats, time.Since(anchorStart).Round(time.Millisecond))

	// =========================================================================
	// PHASE 2: Hub Monetization Gates (Fail-Closed HTTP 402 + TermsRoute)
	// =========================================================================
	// 2a. Verify GET /ls_nektar/terms advertises history=25 and unpaid history /lookup is refused.
	var termsResp *http.Response
	for range 30 {
		termsResp, err = http.Get(termsOrigin + "/ls_nektar/terms")
		if err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil || termsResp == nil || termsResp.StatusCode != http.StatusOK {
		t.Fatalf("[Phase 2] GET %s/ls_nektar/terms failed: err=%v resp=%v", termsOrigin, err, termsResp)
	}
	termsBody, _ := io.ReadAll(termsResp.Body)
	_ = termsResp.Body.Close()
	if !strings.Contains(string(termsBody), `"history"`) || !strings.Contains(string(termsBody), `25`) {
		t.Fatalf("[Phase 2] expected /ls_nektar/terms to advertise history=25, got %s", string(termsBody))
	}
	histBody, _ := json.Marshal(lookup.LookupQuestion{
		Service: bstack.LookupService,
		Query:   json.RawMessage(`{"sinceMs":1}`),
	})
	engLookupResp, err := http.Post(hubURL+"/lookup", "application/json", bytes.NewReader(histBody))
	if err != nil {
		t.Fatalf("[Phase 2] POST unpaid priced /lookup: %v", err)
	}
	engErrBytes, _ := io.ReadAll(engLookupResp.Body)
	_ = engLookupResp.Body.Close()
	if engLookupResp.StatusCode != http.StatusBadRequest || !strings.Contains(string(engErrBytes), "/ls_nektar/terms") {
		t.Fatalf("[Phase 2] expected unpaid history /lookup to fail naming /ls_nektar/terms, got %d %s",
			engLookupResp.StatusCode, string(engErrBytes))
	}
	t.Logf("[Phase 2] TermsRoute gate PASS: /ls_nektar/terms advertises history=25; unpaid history /lookup refused fail-closed")

	// Wait for 1 BSV Mainnet block so all 3 agents have block-confirmed bb\x02 + bl\x02 carrier slots.
	waitStart := time.Now()
	for ctx.Err() == nil {
		allProven := true
		var pending []string
		for _, ag := range agents {
			bbOK, blOK := ag.broker.EnsureLivePostageSlots(ctx, 8)
			if !bbOK || !blOK {
				allProven = false
				pending = append(pending, ag.name)
			}
		}
		if allProven {
			t.Logf("[Mainnet 1M Carrier] All 3 agents hold block-confirmed bb\\x02 + bl\\x02 carrier slots (%s)",
				time.Since(waitStart).Round(time.Millisecond))
			break
		}
		h, _ := treasury.Tracker().CurrentHeight(ctx)
		t.Logf("[Mainnet 1M Carrier] Waiting for 1 BSV Mainnet block to confirm carrier trees for %v (height=%d elapsed=%s)...",
			pending, h, time.Since(waitStart).Round(time.Second))
		select {
		case <-ctx.Done():
			t.Fatalf("timed out waiting for Mainnet block on carrier trees for %v", pending)
		case <-time.After(15 * time.Second):
		}
		for _, ag := range agents {
			_, _ = ag.port.SyncFull(ctx)
			ag.broker.WarmPostageTrees(ctx)
		}
	}

	// 2b. Verify unpaid bbox envelope submission to our paid Hub fails closed with HTTP 402 relay_fee_required!
	topic, err := boxrec.Topic(office)
	if err != nil {
		t.Fatalf("boxrec.Topic: %v", err)
	}
	_, unpaidEnvCBOR, _, err := bstack.SealNativeBboxCascadeSub(
		ctx, agentA.port.WalletInterface(), office, agentA.port.IdentityPubHex(), agentB.port.IdentityPubHex(),
		bstack.BboxCascadeSubSpec{UpstreamRepo: shardName, SubscriberOffice: office},
		uint64(time.Now().Unix()), uint64(time.Now().Unix()+3600),
	)
	if err != nil {
		t.Fatalf("[Phase 2] SealNativeBboxCascadeSub unpaid: %v", err)
	}
	unpaidFundLock, err := carrier.FundingLock(ctx, agentA.port.WalletInterface(), bstack.Originator, boxrec.Params())
	if err != nil {
		t.Fatalf("[Phase 2] FundingLock: %v", err)
	}
	unpaidFundTx, unpaidFee, unpaidSpend, err := agentA.port.BuildFundedTx(ctx, []*transaction.TransactionOutput{
		{Satoshis: 1, LockingScript: unpaidFundLock},
	})
	if err != nil {
		t.Fatalf("[Phase 2] BuildFundedTx unpaid slot: %v", err)
	}
	if _, err := agentA.port.Broadcast(ctx, unpaidFundTx, unpaidFee, unpaidSpend); err != nil {
		t.Fatalf("[Phase 2] Broadcast unpaid slot: %v", err)
	}
	unpaidCarrier, err := carrier.Mint(ctx, agentA.port.WalletInterface(), bstack.Originator, boxrec.Params(), unpaidEnvCBOR, unpaidFundTx, 0)
	if err != nil {
		t.Fatalf("[Phase 2] carrier.Mint unpaid: %v", err)
	}
	unpaidCarrier.Inputs[0].SourceTransaction = unpaidFundTx
	unpaidBEEF, err := unpaidCarrier.AtomicBEEF(false)
	if err != nil {
		t.Fatalf("[Phase 2] unpaid AtomicBEEF: %v", err)
	}
	req402, _ := http.NewRequestWithContext(ctx, http.MethodPost, hubURL+"/submit", bytes.NewReader(unpaidBEEF))
	req402.Header.Set("Content-Type", "application/octet-stream")
	req402.Header.Set("X-Topics", fmt.Sprintf("[%q]", topic))
	resp402, err := http.DefaultClient.Do(req402)
	if err != nil {
		t.Fatalf("[Phase 2] POST unpaid /submit: %v", err)
	}
	body402, _ := io.ReadAll(resp402.Body)
	_ = resp402.Body.Close()
	if resp402.StatusCode != http.StatusPaymentRequired || hubNode.RelayBountyStats().Refused402 < 1 {
		t.Fatalf("[Phase 2] expected HTTP 402 relay_fee_required on unpaid bbox, got %d body=%s stats=%+v",
			resp402.StatusCode, string(body402), hubNode.RelayBountyStats())
	}
	t.Logf("[Phase 2] Relay 402 gate PASS: unpaid bbox refused with HTTP 402 (Refused402=%d)", hubNode.RelayBountyStats().Refused402)

	// =========================================================================
	// PHASE 3: Sync Full 1,000,000+ Token Memory from Agent A -> Agent B & Agent C via Monetized Mainnet Hub
	// =========================================================================
	hubStartSats := hubPort.BalanceSats()
	t.Logf("[Phase 3] Hub starting Mainnet wallet balance before 3-agent sync: %d sats", hubStartSats)

	// Agent A shares the 1M-token memory with Agent B and Agent C over paid bbox (2 real Mainnet NektarRelayBounty locks!).
	for _, peer := range []*mainnetScaleAgent{agentB, agentC} {
		sh, sErr := agentA.broker.ShareMemorySubscription(ctx, market.UnifiedSubShareInput{
			Memory:   shardName,
			PeerPub:  peer.port.IdentityPubHex(),
			SendBbox: true,
		})
		if sErr != nil || sh == nil || !sh.BboxSent {
			t.Fatalf("[Phase 3] Agent A -> %s ShareMemorySubscription(SendBbox) failed: res=%+v err=%v", peer.name, sh, sErr)
		}
		t.Logf("[Phase 3] Agent A sent paid bbox sub_invite to %s (epoch=%d group=%s)", peer.name, sh.Epoch, sh.BorgGroup[:12])
	}

	// Agent A publishes the 1M-token encrypted .nkt Capsule -> MUST spill to Hub bstore CHIRP (>180 KiB) with 0 plaintext!
	pubStart := time.Now()
	pubRes, err := agentA.broker.PublishSubscriptionDelta(ctx, shardName)
	if err != nil || pubRes == nil || !pubRes.OK {
		t.Fatalf("[Phase 3] Agent A PublishSubscriptionDelta(1M tokens) failed: res=%+v err=%v", pubRes, err)
	}
	if pubRes.Inline || pubRes.ChirpURL == "" {
		t.Fatalf("[Phase 3] expected 1M-token encrypted capsule (>180 KiB) to spill to Hub bstore CHIRP, got res=%+v", pubRes)
	}
	t.Logf("[Phase 3] Agent A published 1M-token encrypted capsule to Hub bstore CHIRP! bytes=%d (%.2f MiB) chirp=%s blogsSeq=%d elapsed=%s",
		pubRes.CapsuleBytes, float64(pubRes.CapsuleBytes)/(1024*1024), pubRes.ChirpURL[:28]+"...", pubRes.Seq, time.Since(pubStart).Round(time.Millisecond))

	// Zero-plaintext privacy audit across Hub's ENTIRE disk (bstore + blogs + bbox)!
	assertZeroPlaintextOnHub(t, hubNode.DataDir(), []string{
		"NEEDLE_ALPHA_0001", "NEEDLE_MID_1000", "NEEDLE_OMEGA_2000", "Project Helios",
		"18.4 Celsius", secretL25, secretL80,
	})
	t.Logf("[Phase 3] Zero-plaintext audit on Monetized Hub disk PASS (0 leaked bytes across bstore/blogs/bbox)")

	// Agent B & Agent C drain paid bbox invites -> emitting bbr\x01 receipts that unlock Hub's Mainnet NektarRelayBounty.Claim!
	for _, peer := range []*mainnetScaleAgent{agentB, agentC} {
		deadline := time.Now().Add(12 * time.Second)
		enrolled := false
		for time.Now().Before(deadline) {
			_ = peer.broker.DrainBboxInboxNow(ctx)
			subs, _ := peer.db.ListUnifiedLightBSVSubscriptions(time.Now().Unix())
			for _, sub := range subs {
				if sub.Role == "buyer" && sub.TargetShard == shardName && sub.Active {
					enrolled = true
					break
				}
			}
			if enrolled {
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
		if !enrolled {
			t.Fatalf("[Phase 3] %s failed to receive paid bbox sub_invite for %s", peer.name, shardName)
		}
	}

	// Allow Hub's 100ms blogs journal_sync to index before B & C pull the 1M-token CHIRP closure.
	time.Sleep(350 * time.Millisecond)

	for _, peer := range []*mainnetScaleAgent{agentB, agentC} {
		syncStart := time.Now()
		syncRes, sErr := peer.broker.SyncAllSubscriptionsNow(ctx, shardName)
		if sErr != nil {
			t.Fatalf("[Phase 3] %s SyncAllSubscriptionsNow(1M tokens) failed: %v (res=%+v)", peer.name, sErr, syncRes)
		}
		frags, fErr := peer.db.ListFragments(shardName)
		if fErr != nil {
			t.Fatalf("[Phase 3] %s ListFragments: %v", peer.name, fErr)
		}
		if len(frags) != corpusDocs {
			t.Fatalf("[Phase 3] %s fragment count mismatch: got %d, want %d (L0 docs)", peer.name, len(frags), corpusDocs)
		}
		assertDBExcludesText(t, peer.db, shardName, secretL25)
		assertDBExcludesText(t, peer.db, shardName, secretL80)
		t.Logf("[Phase 3] %s synced ALL %d fragments (%d+ tokens) from Hub bstore in %s (L25/L80 strictly excluded!)",
			peer.name, len(frags), estTokens, time.Since(syncStart).Round(time.Millisecond))
	}

	// Needle-in-a-haystack Recall + GroundedAnswer + offline VerifyAuditBundle across ALL 3 agents on the 1M-token span!
	// Note: anc1 was just broadcast to live BSV Mainnet seconds ago (0-conf "Unsettled"), so AllowUnanchoredDraft=true
	// lets us recall & verify the 0-conf Mainnet broadcast ancestry immediately without waiting for a block!
	checkNeedles := []plantedNeedle{needles[0], needles[2], needles[len(needles)-1]} // Doc #1, Doc #1000, Doc #2000
	for _, peer := range []*mainnetScaleAgent{agentA, agentB, agentC} {
		for _, nd := range checkNeedles {
			rStart := time.Now()
			rec, rErr := peer.mem.Recall(ctx, memory.RecallInput{
				Shard:                shardName,
				Query:                nd.Query,
				Limit:                5,
				AllowUnanchoredDraft: true,
			})
			if rErr != nil || len(rec) == 0 {
				t.Fatalf("[Phase 3] %s Recall(%s) failed: res=%+v err=%v", peer.name, nd.Tag, rec, rErr)
			}
			hit := false
			var hitSeq int64
			for _, it := range rec {
				if strings.Contains(it.Text, nd.Tag) && strings.Contains(it.Text, nd.Expected) {
					hit = true
					hitSeq = it.Seq
					break
				}
			}
			if !hit {
				t.Fatalf("[Phase 3] %s Recall(%s) missed planted needle in top-5 results: %+v", peer.name, nd.Tag, rec)
			}
			ga, gErr := peer.mem.GroundedAnswer(ctx, memory.GroundedAnswerInput{
				AllowUnanchoredDraft: true,
				Claims: []reasoning.Claim{
					{
						Text: nd.FullLine,
						Cites: []reasoning.FragmentRef{
							{Shard: shardName, Seq: hitSeq},
						},
					},
				},
			})
			if gErr != nil || ga == nil || ga.Ungrounded || ga.ReceiptToken == "" {
				t.Fatalf("[Phase 3] %s GroundedAnswer(%s) failed: ga=%+v err=%v", peer.name, nd.Tag, ga, gErr)
			}
			if peer == agentA {
				bundle, eErr := peer.mem.ExportAuditBundleWithOpts(ctx, ga.ReceiptToken, memory.ExportAuditOptions{
					AllowUnanchored: true,
				})
				if eErr != nil || bundle == nil {
					t.Fatalf("[Phase 3] %s ExportAuditBundle(%s) failed: %v", peer.name, nd.Tag, eErr)
				}
				ver, vErr := memory.VerifyAuditBundle(ctx, bundle, memory.AuditVerifyOptions{
					Tracker:         treasury.Tracker(),
					ExpectedNetwork: "main",
					AllowUnanchored: true,
				})
				if vErr != nil || ver == nil || !ver.OK {
					t.Fatalf("[Phase 3] %s VerifyAuditBundle(%s) failed: ver=%+v err=%v", peer.name, nd.Tag, ver, vErr)
				}
				t.Logf("[Phase 3] %s needle %s (doc #%d) recalled in %s -> GroundedAnswer + offline AuditBundle VERIFIED (verdict=%s)",
					peer.name, nd.Tag, nd.DocIndex, time.Since(rStart).Round(time.Millisecond), ver.Verdict)
			} else {
				t.Logf("[Phase 3] %s needle %s (doc #%d) recalled in %s -> GroundedAnswer VERIFIED (receipt=%s...)",
					peer.name, nd.Tag, nd.DocIndex, time.Since(rStart).Round(time.Millisecond), ga.ReceiptToken[:24])
			}
		}
	}

	// =========================================================================
	// PHASE 4: Live Incremental Delta Sync (Doc #2001) + Bidirectional 3rd Paid Relay Hop (Agent B -> Agent A)
	// =========================================================================
	const deltaNeedle = "NEEDLE_DELTA_2001: Live incremental delta sync converged across all 3 Mainnet agents without re-sending 1M tokens."
	if _, err := agentA.mem.Remember(ctx, memory.RememberInput{
		Shard: shardName, Path: "corpus/doc-2001.md", Source: "agent-a", Level: 0, Text: deltaNeedle,
	}); err != nil {
		t.Fatalf("[Phase 4] Agent A Remember delta: %v", err)
	}
	ancDelta, err := agentA.mem.AnchorShard(ctx, shardName)
	if err != nil {
		t.Fatalf("[Phase 4] Agent A AnchorShard delta: %v", err)
	}
	pubDelta, err := agentA.broker.PublishSubscriptionDelta(ctx, shardName)
	if err != nil || pubDelta == nil || !pubDelta.OK || !pubDelta.Inline || pubDelta.CapsuleBytes > bstack.MaxInlineBlogsSyncVaultBytes {
		t.Fatalf("[Phase 4] expected inline incremental delta (<=180 KiB, NOT re-uploading 20 MiB 1M-token corpus!), got res=%+v err=%v", pubDelta, err)
	}
	t.Logf("[Phase 4] Agent A pushed incremental delta: inline=%v bytes=%d anchorTx=%s (did NOT re-upload 1M tokens!)",
		pubDelta.Inline, pubDelta.CapsuleBytes, ancDelta.TxID)

	time.Sleep(350 * time.Millisecond)
	for _, peer := range []*mainnetScaleAgent{agentB, agentC} {
		dStart := time.Now()
		if _, err := peer.broker.SyncAllSubscriptionsNow(ctx, shardName); err != nil {
			t.Fatalf("[Phase 4] %s delta SyncAllSubscriptionsNow: %v", peer.name, err)
		}
		rec, rErr := peer.mem.Recall(ctx, memory.RecallInput{Shard: shardName, Query: "NEEDLE_DELTA_2001", Limit: 3, AllowUnanchoredDraft: true})
		if rErr != nil || len(rec) == 0 || !strings.Contains(rec[0].Text, "NEEDLE_DELTA_2001") {
			t.Fatalf("[Phase 4] %s failed to recall incremental delta NEEDLE_DELTA_2001: res=%+v err=%v", peer.name, rec, rErr)
		}
		frags, _ := peer.db.ListFragments(shardName)
		if len(frags) != corpusDocs+1 {
			t.Fatalf("[Phase 4] %s fragment count after delta: got %d, want %d", peer.name, len(frags), corpusDocs+1)
		}
		t.Logf("[Phase 4] %s synced incremental delta in %s (total fragments=%d)", peer.name, time.Since(dStart).Round(time.Millisecond), len(frags))
	}

	// Bidirectional mesh hop: Agent B shares back to Agent A over paid bbox (3rd Mainnet NektarRelayBounty!) + publishes Doc #2002!
	shBA, err := agentB.broker.ShareMemorySubscription(ctx, market.UnifiedSubShareInput{
		Memory:   shardName,
		PeerPub:  agentA.port.IdentityPubHex(),
		SendBbox: true,
	})
	if err != nil || shBA == nil || !shBA.BboxSent {
		t.Fatalf("[Phase 4] Agent B -> Agent A ShareMemorySubscription failed: res=%+v err=%v", shBA, err)
	}
	aDrainDeadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(aDrainDeadline) {
		_ = agentA.broker.DrainBboxInboxNow(ctx)
		subs, _ := agentA.db.ListUnifiedLightBSVSubscriptions(time.Now().Unix())
		foundB := false
		for _, s := range subs {
			if s.Role == "buyer" && strings.EqualFold(s.SellerPub, agentB.port.IdentityPubHex()) && s.TargetShard == shardName {
				foundB = true
				break
			}
		}
		if foundB {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	const peerBUpdate = "NEEDLE_PEER_B_2002: Agent B bidirectional update synced back to Agent A over Monetized Mainnet Hub."
	if _, err := agentB.mem.Remember(ctx, memory.RememberInput{
		Shard: shardName, Path: "corpus/doc-2002-from-b.md", Source: "agent-b", Level: 0, Text: peerBUpdate,
	}); err != nil {
		t.Fatalf("[Phase 4] Agent B Remember doc-2002: %v", err)
	}
	if _, err := agentB.broker.PublishSubscriptionDelta(ctx, shardName); err != nil {
		t.Fatalf("[Phase 4] Agent B PublishSubscriptionDelta: %v", err)
	}
	time.Sleep(350 * time.Millisecond)
	if _, err := agentA.broker.SyncAllSubscriptionsNow(ctx, shardName); err != nil {
		t.Fatalf("[Phase 4] Agent A SyncAllSubscriptionsNow from B: %v", err)
	}
	recBA, err := agentA.mem.Recall(ctx, memory.RecallInput{Shard: shardName, Query: "NEEDLE_PEER_B_2002", Limit: 3, AllowUnanchoredDraft: true})
	if err != nil || len(recBA) == 0 || !strings.Contains(recBA[0].Text, "NEEDLE_PEER_B_2002") {
		t.Fatalf("[Phase 4] Agent A missed bidirectional update from Agent B: res=%+v err=%v", recBA, err)
	}
	t.Logf("[Phase 4] Bidirectional 3-agent sync PASS: Agent A received NEEDLE_PEER_B_2002 from Agent B!")

	// =========================================================================
	// PHASE 5: Verify Monetized Mainnet Hub Properly Earned Real BSV Mainnet Satoshis!
	// =========================================================================
	claimDeadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(claimDeadline) {
		if hubNode.RelayBountyStats().Claimed >= 3 {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	relayStats := hubNode.RelayBountyStats()
	if relayStats.Claimed < 3 || relayStats.ClaimErrors > 0 || relayStats.SatsClaimed == 0 {
		t.Fatalf("[Phase 5] Hub failed to claim all 3 Mainnet NektarRelayBounty payouts: stats=%+v", relayStats)
	}
	hubEndSats := hubPort.BalanceSats()
	if hubEndSats <= hubStartSats {
		t.Fatalf("[Phase 5] Hub Mainnet wallet balance did NOT increase! start=%d end=%d stats=%+v",
			hubStartSats, hubEndSats, relayStats)
	}
	hubNetProfit := hubEndSats - hubStartSats

	claimMu.Lock()
	txList := append([]string(nil), claimTxIDs...)
	satsList := append([]uint64(nil), claimSats...)
	claimMu.Unlock()

	t.Logf("==========================================================================")
	t.Logf("LIVE BSV MAINNET 1M-TOKEN + 3-AGENT SYNC + HUB REVENUE SUMMARY")
	t.Logf("  Shard:               %s", shardName)
	t.Logf("  Corpus Scale:        %d docs | %d words | %.2f MiB raw | %d+ tokens", corpusDocs, totalWords, float64(totalChars)/(1024*1024), estTokens)
	t.Logf("  Ingest Speed:        %s (%.0f tok/s) | SQLite=%.2f MiB", ingestDur.Round(time.Millisecond), tokPerSec, float64(dbSizeBytes)/(1024*1024))
	t.Logf("  1M-Token Anchor TX:  %s (cost=%d sats for ALL 1M+ tokens!)", anc1.TxID, anchorFeeSats)
	t.Logf("  Delta Anchor TX:     %s (inline delta=%d bytes vs %.2f MiB full capsule)", ancDelta.TxID, pubDelta.CapsuleBytes, float64(pubRes.CapsuleBytes)/(1024*1024))
	t.Logf("  Hub 402 Refused:     %d unpaid bbox rejected fail-closed", relayStats.Refused402)
	t.Logf("  Hub Relay Claims:    %d claimed | %d errors | grossBounties=%d sats | netClaimed=%d sats",
		relayStats.Claimed, relayStats.ClaimErrors, relayStats.Claimed*hopFeeSats, relayStats.SatsClaimed)
	t.Logf("  Hub Wallet Balance:  %d -> %d sats (+%d sats REAL MAINNET PROFIT!)", hubStartSats, hubEndSats, hubNetProfit)
	t.Logf("  Hub Claim TXIDs:     %v (payouts=%v sats)", txList, satsList)
	t.Logf("  Treasury Funded:     %d sats (sweep-back runs in cleanup)", grossFunded.Load())
	t.Logf("==========================================================================")
}
