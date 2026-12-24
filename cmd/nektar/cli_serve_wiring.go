package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bsv-blockchain/go-sdk/transaction"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/eventbus"
	"github.com/kryptokrates/nektar-core/hub"
	nwallet "github.com/kryptokrates/nektar-core/wallet"
	"github.com/kryptokrates/nektar/internal/judge"

	"github.com/kryptokrates/nektar-core/merkle"
)

func initEmbeddedHub(rt *runtimeBundle, opts serveOptions) (*hub.Node, error) {
	hostDir := ""
	if (rt.mem.Chain().Network() != "memory" || opts.dataDir != "" || os.Getenv("NEKTAR_DATA_DIR") != "") && !opts.ephemeral {
		hostDir = filepath.Join(rt.dataDir, "hub_host")
	}
	hubNode, err := hub.NewNode(hub.Config{
		Network:       rt.mem.Chain().Network(),
		DataDir:       hostDir,
		EnableFinger:  true,
		EnableBbox:    true,
		EnableBlogs:   true,
		EnableBorg:    true,
		EnableBsecret: true,
		EnableBstore:  true,
		EnableBdns:    true,
		EnableBweb:    true,
		EnableFabric:  os.Getenv("NEKTAR_HUB_BRC223_UDP") != "",
		Getenv:        os.Getenv,
		Wallet:        rt.mem.Chain().WalletInterface(),
		ChainTracker:  rt.mem.Chain().Tracker(),
		HeaderHandler: rt.mem.Chain().HeaderStoreHandler(),
	})
	if err != nil {
		return nil, err
	}
	if sponsorEnvEnabled(os.Getenv) {
		floorSats := parseSponsorReserveFloor(os.Getenv)
		hubNode.SetSponsoredNotarizerPortWithFloor(rt.mem.Chain(), 20*time.Second, floorSats)
	}
	return hubNode, nil
}

func sponsorEnvEnabled(getenv func(string) string) bool {
	if getenv == nil {
		return false
	}
	v := strings.ToLower(strings.TrimSpace(getenv("NEKTAR_SPONSOR_ENABLED")))
	return v == "1" || v == "true" || v == "yes" || v == "on"
}

func parseSponsorReserveFloor(getenv func(string) string) uint64 {
	const defaultFloor uint64 = 250_000
	if getenv == nil {
		return defaultFloor
	}
	raw := strings.TrimSpace(getenv("NEKTAR_SPONSOR_RESERVE_FLOOR_SATS"))
	if raw == "" {
		return defaultFloor
	}
	n, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return defaultFloor
	}
	return n
}

// wireEmbeddedHub binds hubNode.Handler() onto its own bare-origin TCP listener (never a /hub subpath).
func wireEmbeddedHub(ctx context.Context, rt *runtimeBundle, hubNode *hub.Node, hubListen, pubURL string) (string, func(), error) {
	hubNode.SetEventBus(rt.mem.EventBus())
	if rt.disc != nil {
		rt.disc.SetLocalHandle(os.Getenv("NEKTAR_HANDLE"), pubURL, hubNode.DefaultBboxOffice())
		hubNode.SetHandleResolver(rt.disc.WellKnownHandleHandler("", hubNode.DefaultBboxOffice()))
		hubNode.SetHandleRegistrar(rt.disc.WellKnownHandleRegisterHandler("", hubNode.DefaultBboxOffice(), hubNode.BRC104Caller))
	}
	if rt.disc != nil && rt.mem != nil && rt.mem.Chain() != nil {
		if sg := rt.mem.Chain().SpendGuard(); sg != nil {
			rt.disc.SetHubFeePolicy(func(_ string, sats uint64) error {
				return sg.Check(0, sats)
			}, nil)
		}
	}

	listenAddr := strings.TrimSpace(hubListen)
	if listenAddr == "" {
		listenAddr = "127.0.0.1:18421"
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", listenAddr)
	if err != nil {
		return "", nil, fmt.Errorf("bind bare-origin overlay host (%s): %w", listenAddr, err)
	}
	actualPort := ln.Addr().(*net.TCPAddr).Port
	localOrigin := fmt.Sprintf("http://127.0.0.1:%d", actualPort)
	if ov := strings.TrimRight(strings.TrimSpace(os.Getenv("NEKTAR_OVERLAY_ORIGIN")), "/"); ov != "" {
		localOrigin = ov
	}

	engSrv := &http.Server{
		Handler:           hubNode.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       90 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
	go func() {
		if lErr := engSrv.Serve(ln); lErr != nil && !errors.Is(lErr, http.ErrServerClosed) {
			log.Printf("bare-origin overlay host (%s) error: %v", listenAddr, lErr)
		}
	}()
	cleanup := func() {
		hubNode.CloseSSE()
		sCtx, sCancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer sCancel()
		_ = engSrv.Shutdown(sCtx)
	}
	return localOrigin, cleanup, nil
}

// wireChainCallbacks wires Monitor verified-BUMP OnTxMined & WitnessedTracker OnReorg callbacks across memory and hub.
func wireChainCallbacks(ctx context.Context, rt *runtimeBundle, hubNode *hub.Node) {
	rt.mem.Chain().OnTxMined(func(txid string, height uint32, mp *transaction.MerklePath) {
		mCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		_, _ = rt.mem.RefreshAnchorProofByTxID(mCtx, txid, height, mp)
		if rt.disc != nil {
			rt.disc.CarrierTree(nil).OnTxMined(txid, height, mp)
		}
		if bus := rt.mem.EventBus(); bus != nil {
			bus.Publish("chain:tx_mined", "tx_mined", txid)
		}
	})
	rt.mem.Chain().OnReorg(func(forkHeight uint32, _ []string) {
		rCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		if _, rErr := rt.mem.HandleReorg(forkHeight); rErr != nil {
			log.Printf("serve: mem HandleReorg height=%d: %v", forkHeight, rErr)
		}
		if rt.disc != nil {
			rt.disc.CarrierTree(nil).HandleReorg(forkHeight)
		}
		if hubNode != nil {
			if rErr := hubNode.HandleReorg(rCtx, forkHeight); rErr != nil {
				log.Printf("serve: hub HandleReorg height=%d: %v", forkHeight, rErr)
			}
		}
		if bus := rt.mem.EventBus(); bus != nil {
			bus.Publish("chain:reorg", "chain_reorg", forkHeight)
		}
	})
}

type dirtyShardQueue struct {
	mu       sync.Mutex
	shards   map[string]struct{}
	retryAt  map[string]time.Time
	failures map[string]int
	wake     chan struct{}
}

func newDirtyShardQueue() *dirtyShardQueue {
	return &dirtyShardQueue{
		shards:   make(map[string]struct{}, 16),
		retryAt:  make(map[string]time.Time, 16),
		failures: make(map[string]int, 16),
		wake:     make(chan struct{}, 1),
	}
}

func (q *dirtyShardQueue) mark(shard string) {
	shard = strings.TrimSpace(shard)
	if shard == "" {
		return
	}
	q.mu.Lock()
	q.shards[shard] = struct{}{}
	delete(q.retryAt, shard)
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

func (q *dirtyShardQueue) markIfAbsent(shard string) {
	shard = strings.TrimSpace(shard)
	if shard == "" {
		return
	}
	q.mu.Lock()
	if _, exists := q.shards[shard]; exists {
		q.mu.Unlock()
		return
	}
	q.shards[shard] = struct{}{}
	q.mu.Unlock()
}

func (q *dirtyShardQueue) drain() []string {
	now := time.Now()
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.shards) == 0 {
		return nil
	}
	batch := make([]string, 0, len(q.shards))
	for sh := range q.shards {
		if due, ok := q.retryAt[sh]; ok && now.Before(due) {
			continue
		}
		batch = append(batch, sh)
		delete(q.shards, sh)
		delete(q.retryAt, sh)
	}
	return batch
}

func (q *dirtyShardQueue) requeue(shard string) {
	q.mu.Lock()
	q.shards[shard] = struct{}{}
	q.mu.Unlock()
}

func (q *dirtyShardQueue) requeueWithBackoff(shard string) time.Duration {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.failures[shard]++
	n := q.failures[shard]
	delay := 30 * time.Second
	for i := 1; i < n && delay < 15*time.Minute; i++ {
		delay *= 2
	}
	if delay > 15*time.Minute {
		delay = 15 * time.Minute
	}
	q.shards[shard] = struct{}{}
	q.retryAt[shard] = time.Now().Add(delay)
	return delay
}

func (q *dirtyShardQueue) clearBackoff(shard string) {
	q.mu.Lock()
	delete(q.failures, shard)
	delete(q.retryAt, shard)
	q.mu.Unlock()
}

func isAutoAnchorMode(rt *runtimeBundle) bool {
	if rt == nil || rt.mem == nil || rt.mem.DB() == nil {
		return true
	}
	if core.IsOfflineMode(rt.dataDir) {
		return false
	}
	isClientWallet := rt.mem.Chain() != nil && rt.mem.Chain().WalletMode() == "client"
	var st struct {
		Mode string `json:"mode"`
	}
	if ok, err := rt.mem.DB().GetJSON("anchor_policy_v1", &st); err == nil && ok {
		switch strings.ToLower(strings.TrimSpace(st.Mode)) {
		case "manual":
			return false
		case "auto":
			return true
		}
	}
	// Interactive BRC-100 desktop wallets (BSV Desktop / Metanet Desktop) prompt on every
	// CreateAction — default to manual ONLY when 0-sat Sponsored Notarization relays are unavailable.
	// When sponsored relays are active, 0-sat BRC-104 notarization runs silently every 20s without popups.
	if isClientWallet && !rt.hasSponsorRelays {
		return false
	}
	return true
}

func pauseAutoAnchorToManual(rt *runtimeBundle, cadenceSec int64, reason string) {
	if rt == nil || rt.mem == nil || rt.mem.DB() == nil {
		return
	}
	_ = rt.mem.DB().SetJSON("anchor_policy_v1", map[string]any{
		"mode":       "manual",
		"cadenceSec": max(cadenceSec, 20),
	})
	log.Printf("memory auto-anchor paused (switched to manual after BRC-100 wallet denial: %s); click 'Seal now' when ready to sign", reason)
}

func isAutoAnchorableShard(shard string) bool {
	sh := strings.TrimSpace(shard)
	if sh == "" || sh == judge.AccessLogShard || sh == judge.DecisionsShard {
		return false
	}
	lower := strings.ToLower(sh)
	return !strings.HasPrefix(lower, "code-") && !strings.HasPrefix(lower, "repo-")
}

func seedDirtyUnanchoredShards(hCtx context.Context, rt *runtimeBundle, q *dirtyShardQueue) {
	shards, err := rt.mem.DB().ListShards()
	if err != nil {
		return
	}
	for _, sh := range shards {
		if hCtx.Err() != nil {
			return
		}
		if !isAutoAnchorableShard(sh) {
			continue
		}
		if un, uErr := rt.mem.DB().ListUnanchored(sh); uErr == nil && len(un) > 0 {
			q.markIfAbsent(sh)
			continue
		}
		if _, hasAdj, aErr := rt.mem.DB().LatestUnanchoredAdjudicationTransition(sh); aErr == nil && hasAdj {
			q.markIfAbsent(sh)
		}
	}
}

func sortDirtyShardsNewestFirst(rt *runtimeBundle, batch []string) {
	if len(batch) <= 1 || rt == nil || rt.mem == nil || rt.mem.DB() == nil {
		return
	}
	latest := make(map[string]int64, len(batch))
	for _, sh := range batch {
		var maxTS int64
		if un, err := rt.mem.DB().ListUnanchored(sh); err == nil {
			for _, f := range un {
				if f.CreatedAt > maxTS {
					maxTS = f.CreatedAt
				}
			}
		}
		if tr, hasAdj, err := rt.mem.DB().LatestUnanchoredAdjudicationTransition(sh); err == nil && hasAdj && tr.CreatedAt > maxTS {
			maxTS = tr.CreatedAt
		}
		latest[sh] = maxTS
	}
	sort.Slice(batch, func(i, j int) bool {
		if latest[batch[i]] != latest[batch[j]] {
			return latest[batch[i]] > latest[batch[j]]
		}
		return batch[i] < batch[j]
	})
}

type localAnchorFlushState struct {
	lastFuelAttempt time.Time
	loggedNoFunds   bool
}

func (st *localAnchorFlushState) flushBatch(hCtx context.Context, rt *runtimeBundle, q *dirtyShardQueue) {
	if !isAutoAnchorMode(rt) {
		return
	}
	batch := q.drain()
	if len(batch) == 0 || hCtx.Err() != nil {
		return
	}
	ch := rt.mem.Chain()
	if ch != nil && ch.Network() == "testnet" && ch.BalanceSats() == 0 && rt.disc != nil && time.Since(st.lastFuelAttempt) > 60*time.Second {
		st.lastFuelAttempt = time.Now()
		if txid, sats, fErr := rt.disc.EnsureTestnetStarterFuel(hCtx); fErr == nil && sats > 0 {
			log.Printf("auto-fueled testnet wallet with %d starter sats (tx %s)", sats, txid)
			st.loggedNoFunds = false
		} else if fErr != nil && !isSponsorExplicitlyDisabled() && !st.loggedNoFunds {
			log.Printf("testnet starter fuel unavailable (%v)", fErr)
		}
	}
	if ch != nil && ch.Network() != "memory" && ch.BalanceSats() == 0 && !rt.hasSponsorRelays {
		for _, sh := range batch {
			q.requeue(sh)
		}
		if !st.loggedNoFunds {
			addr, _ := ch.FundAddress()
			log.Printf("memory auto-anchor deferred (0 spendable sats on %s; memories remain signed locally until %s is funded)", ch.Network(), addr)
			st.loggedNoFunds = true
		}
		return
	}
	st.loggedNoFunds = false
	sortDirtyShardsNewestFirst(rt, batch)
	// When using 0-sat Sponsored Notarization relays, pace large backlogs to 3 shards per 20s tick
	// so freshly written shards anchor immediately without tripping per-minute Hub sponsor rate limits.
	const maxSponsoredPerTick = 3
	if ch != nil && ch.Network() != "memory" && ch.BalanceSats() == 0 && rt.hasSponsorRelays && len(batch) > maxSponsoredPerTick {
		for _, sh := range batch[maxSponsoredPerTick:] {
			q.requeue(sh)
		}
		batch = batch[:maxSponsoredPerTick]
	}
	isClientWallet := ch != nil && ch.WalletMode() == "client"
	usingSponsor := ch != nil && ch.Network() != "memory" && ch.BalanceSats() == 0 && rt.hasSponsorRelays
	anchorTimeout := 20 * time.Second
	if usingSponsor {
		// Sponsored Notarization Hubs batch roots across ~20s windows + ARC broadcast + optional failover.
		anchorTimeout = 45 * time.Second
	}
	var flushed []merkle.SuperBatchEntry
	for _, sh := range batch {
		if hCtx.Err() != nil {
			return
		}
		pCtx, cancel := context.WithTimeout(hCtx, anchorTimeout)
		anchored, aErr := rt.mem.AnchorShard(pCtx, sh)
		cancel()
		if aErr != nil {
			if isClientWallet && !usingSponsor && nwallet.IsDesktopPromptRejected(aErr) {
				pauseAutoAnchorToManual(rt, 20, aErr.Error())
				return
			}
			delay := q.requeueWithBackoff(sh)
			log.Printf("memory auto-anchor %q warning (backing off %s): %v", sh, delay, aErr)
			continue
		}
		q.clearBackoff(sh)
		if anchored != nil && anchored.RootHex != "" {
			flushed = append(flushed, merkle.SuperBatchEntry{
				Shard:   sh,
				BatchN:  anchored.N,
				RootHex: anchored.RootHex,
			})
		}
	}
	if len(flushed) > 0 {
		if sb, sbErr := merkle.BuildSuperMerkleBatch(flushed); sbErr == nil && sb != nil {
			if bus := rt.mem.EventBus(); bus != nil {
				bus.Publish("anchor:super_batch", "super_batch_anchored", sb)
			}
		}
	}
}

func resolveLocalDebounceDuration(anchorCadenceSec int64) time.Duration {
	switch {
	case anchorCadenceSec == 0:
		return 250 * time.Millisecond
	case anchorCadenceSec > 0:
		return time.Duration(anchorCadenceSec) * time.Second
	default:
		return 20 * time.Second
	}
}

func runLocalDirtyAnchorFlusher(hCtx context.Context, rt *runtimeBundle, q *dirtyShardQueue, anchorCadenceSec int64) {
	seedDirtyUnanchoredShards(hCtx, rt, q)
	debounceDur := resolveLocalDebounceDuration(anchorCadenceSec)
	var walletEvCh <-chan eventbus.Event
	if bus := rt.mem.EventBus(); bus != nil {
		if sub := bus.Subscribe([]string{"wallet:sync", "wallet:funded"}, 8); sub != nil {
			walletEvCh = sub.Events()
			defer sub.Close()
		}
	}
	floorTick := time.NewTicker(max(debounceDur, 5*time.Second))
	defer floorTick.Stop()

	var st localAnchorFlushState
	var debounceTimer *time.Timer
	var debounceCh <-chan time.Time
	stopDebounce := func() {
		if debounceTimer == nil {
			return
		}
		if !debounceTimer.Stop() {
			select {
			case <-debounceTimer.C:
			default:
			}
		}
		debounceTimer = nil
		debounceCh = nil
	}
	defer stopDebounce()

	q.mu.Lock()
	hasInitial := len(q.shards) > 0
	q.mu.Unlock()
	if hasInitial {
		debounceTimer = time.NewTimer(debounceDur)
		debounceCh = debounceTimer.C
	}

	for {
		select {
		case <-hCtx.Done():
			return
		case <-q.wake:
			if debounceTimer == nil {
				debounceTimer = time.NewTimer(debounceDur)
				debounceCh = debounceTimer.C
			}
		case <-debounceCh:
			stopDebounce()
			st.flushBatch(hCtx, rt, q)
		case <-walletEvCh:
			stopDebounce()
			st.flushBatch(hCtx, rt, q)
		case <-floorTick.C:
			if debounceTimer == nil {
				if isAutoAnchorMode(rt) {
					seedDirtyUnanchoredShards(hCtx, rt, q)
				}
				st.flushBatch(hCtx, rt, q)
			}
		}
	}
}

func attachLocalAnchorFlusher(ctx context.Context, rt *runtimeBundle) func() {
	hookCtx, cancelHooks := context.WithCancel(ctx)
	var hookMu sync.Mutex
	var hookClosed bool
	var hookWG sync.WaitGroup
	spawnHook := func(fn func(context.Context)) {
		hookMu.Lock()
		if hookClosed {
			hookMu.Unlock()
			return
		}
		hookWG.Add(1)
		hookMu.Unlock()
		go func() {
			defer hookWG.Done()
			fn(hookCtx)
		}()
	}

	anchorCadenceSec := envInt64("NEKTAR_ANCHOR_CADENCE_SEC", 20)
	dirtyQ := newDirtyShardQueue()
	rt.mem.SetOnRemember(func(shard string) {
		if isAutoAnchorableShard(shard) {
			dirtyQ.mark(shard)
		}
	})
	spawnHook(func(hCtx context.Context) {
		runLocalDirtyAnchorFlusher(hCtx, rt, dirtyQ, anchorCadenceSec)
	})
	return func() {
		hookMu.Lock()
		hookClosed = true
		hookMu.Unlock()
		cancelHooks()
		hookWG.Wait()
	}
}

func runPostBootDiscovery(ctx context.Context, rt *runtimeBundle) {
	if rt.disc != nil && rt.mem != nil && rt.mem.Chain() != nil && rt.mem.Chain().Network() != "memory" && rt.mem.Chain().BalanceSats() > 1000 {
		wCtx, wCancel := context.WithTimeout(ctx, 20*time.Second)
		if wErr := rt.disc.CarrierTree(nil).WarmStock(wCtx); wErr != nil {
			log.Printf("discovery carrier tree warm warning: %v", wErr)
		}
		wCancel()
	}
	if bus := rt.mem.EventBus(); bus != nil {
		bus.Publish("system:discovery", "hosts_updated", nil)
	}
}

func startAnchorProofRefresher(ctx context.Context, mem *judge.Service) func() {
	if mem == nil || mem.Chain() == nil || mem.Chain().Network() == "memory" {
		return func() {}
	}
	rCtx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() {
		// DEV-10 (Paper 008 §3): wake immediately on pushed block/tx-mined/admit events;
		// keep a wide 5-minute safety floor (RefreshAnchorProofs is a zero-network no-op when 0 anchors are unsettled).
		var evCh <-chan eventbus.Event
		if bus := mem.EventBus(); bus != nil {
			if sub := bus.Subscribe([]string{"chain:block", "chain:tx_mined", "hub:admit"}, 16); sub != nil {
				evCh = sub.Events()
				defer sub.Close()
			}
		}
		floor := time.NewTicker(5 * time.Minute)
		defer floor.Stop()
		refresh := func() {
			if n, rErr := mem.RefreshAnchorProofs(rCtx); rErr != nil && rCtx.Err() == nil {
				log.Printf("serve: RefreshAnchorProofs warning: %v", rErr)
			} else if n > 0 {
				if bus := mem.EventBus(); bus != nil {
					bus.Publish("anchor:settled", "anchor_settled", n)
				}
			}
		}
		for {
			select {
			case <-rCtx.Done():
				return
			case <-evCh:
				refresh()
			case <-floor.C:
				refresh()
			}
		}
	})
	return func() {
		cancel()
		wg.Wait()
	}
}

func startPeriodicReconciliationFloor(
	ctx context.Context,
	rt *runtimeBundle,
) func() {
	if rt == nil || rt.mem == nil || rt.mem.Chain() == nil || rt.mem.Chain().Network() == "memory" {
		return func() {}
	}
	rCtx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() {
		var evCh <-chan eventbus.Event
		if bus := rt.mem.EventBus(); bus != nil {
			if sub := bus.Subscribe([]string{"chain:block", "chain:tx_mined", "anchor:settled"}, 16); sub != nil {
				evCh = sub.Events()
				defer sub.Close()
			}
		}
		floor := time.NewTicker(5 * time.Minute)
		defer floor.Stop()
		for {
			select {
			case <-rCtx.Done():
				return
			case <-evCh:
				runReconciliationFloorTick(rCtx, rt)
			case <-floor.C:
				runReconciliationFloorTick(rCtx, rt)
			}
		}
	})
	return func() {
		cancel()
		wg.Wait()
	}
}

func runReconciliationFloorTick(rCtx context.Context, rt *runtimeBundle) {
	changed := false
	if nRec, rErr := rt.mem.ReconcilePendingAnchors(rCtx); rErr != nil && rCtx.Err() == nil {
		log.Printf("reconcile floor: pending anchors warning: %v", rErr)
	} else if nRec > 0 {
		log.Printf("reconcile floor: recovered %d pending anchor(s)", nRec)
		changed = true
	}
	if changed {
		if bus := rt.mem.EventBus(); bus != nil {
			bus.Publish("system:reconcile", "reconciled", nil)
		}
	}
	rt.mem.Chain().SweepZeroConf(rCtx)
	if rt.mem.DB() != nil {
		if _, wErr := rt.mem.DB().CheckpointWAL(rCtx); wErr != nil && rCtx.Err() == nil {
			log.Printf("reconcile floor: sqlite wal checkpoint warning: %v", wErr)
		}
	}
}

func envInt64(key string, def int64) int64 {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return def
	}
	return v
}
