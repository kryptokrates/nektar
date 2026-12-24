package server

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/bsv-blockchain/go-sdk/transaction/chaintracker"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

// DefaultFreshnessHubs returns the configured bare-origin Overlay Hubs for anchor_head lookups.
func DefaultFreshnessHubs() []string {
	return []string{"https://overlay.nektar.run", "https://overlay2.nektar.run"}
}

const maxFreshnessLookupBytes = 256 * 1024

func (a *App) shardAnchorTag(shard string) string {
	anchors, err := a.mem.DB().ListAnchors(shard)
	if err != nil || len(anchors) == 0 {
		return ""
	}
	raw, dErr := hex.DecodeString(strings.TrimSpace(anchors[0].TxID))
	if dErr != nil || len(raw) != 32 {
		return ""
	}
	return core.ComputeAnchorShardTag(raw)
}

// handleFreshnessWitness serves GET /v1/freshness/{shardTag}/{leafHex} with a blinded
// 256-bit invalidation SMT proof anchored at the shard's latest BatchAnchorMeta v5 tip.
// Zero plaintext or unrequested fragment IDs are ever returned.
func (a *App) handleFreshnessWitness(w http.ResponseWriter, r *http.Request) {
	if a.mem == nil || a.mem.DB() == nil {
		writeErr(w, http.StatusServiceUnavailable, errors.New("memory engine unavailable"))
		return
	}
	shardTag := strings.ToLower(strings.TrimSpace(r.PathValue("shardTag")))
	leafHex := strings.ToLower(strings.TrimSpace(r.PathValue("leafHex")))
	if len(shardTag) != 64 || len(leafHex) != 64 {
		writeErr(w, http.StatusBadRequest, errors.New("shardTag and leafHex must be 64-char hex"))
		return
	}
	shards, err := a.mem.DB().ListShards()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	targetShard := ""
	for _, sh := range shards {
		if strings.EqualFold(a.shardAnchorTag(sh), shardTag) {
			targetShard = sh
			break
		}
	}
	if targetShard == "" {
		writeErr(w, http.StatusNotFound, errors.New("unknown shardTag"))
		return
	}
	anchors, err := a.mem.DB().ListAnchors(targetShard)
	if err != nil || len(anchors) == 0 {
		writeErr(w, http.StatusNotFound, errors.New("shard has no anchored batches"))
		return
	}
	tip := anchors[len(anchors)-1]
	frags, err := a.mem.DB().ListFragments(targetShard)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	in := make([]protocol.SupersessionFragInput, len(frags))
	for i, f := range frags {
		in[i] = protocol.SupersessionFragInput{
			Shard: f.Shard, Seq: f.Seq, BatchN: f.BatchN,
			Leaf: f.Leaf, Supersedes: f.Supersedes, Forgotten: f.Forgotten, Provenance: f.Provenance,
		}
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	discloseRep := a.isOperatorToken(strings.TrimPrefix(auth, "Bearer "))
	wit, err := protocol.ProveSupersessionWitness(targetShard, in, tip.N, leafHex, discloseRep)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	wit.ShardTag = shardTag
	wit.AnchorTxID = tip.TxID
	wit.BlockHeight = tip.BlockHeight
	writeJSON(w, http.StatusOK, wit)
}

type overlayLookupResponse struct {
	Outputs []struct {
		Beef string `json:"beef"`
	} `json:"outputs"`
	AnchorHeads []bstack.AnchorHeadAd `json:"anchorHeads"`
}

func queryHubAnchorHeads(ctx context.Context, hc *http.Client, base string, qBody []byte) []bstack.AnchorHeadAd {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/lookup", bytes.NewReader(qBody))
	if err != nil {
		return nil
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return nil
	}
	raw, rErr := io.ReadAll(io.LimitReader(resp.Body, maxFreshnessLookupBytes))
	_ = resp.Body.Close()
	if rErr != nil || resp.StatusCode != http.StatusOK {
		return nil
	}
	var lr overlayLookupResponse
	if json.Unmarshal(raw, &lr) != nil {
		return nil
	}
	return lr.AnchorHeads
}

func fetchFreshnessWitness(ctx context.Context, hc *http.Client, witnessURL, shardTag, oldLeafHex string, wantBatchN int64) *protocol.FragmentFreshnessWitness {
	wBase := strings.TrimRight(strings.TrimSpace(witnessURL), "/")
	if wBase == "" {
		return nil
	}
	wReq, err := http.NewRequestWithContext(ctx, http.MethodGet, wBase+"/v1/freshness/"+shardTag+"/"+oldLeafHex, nil)
	if err != nil {
		return nil
	}
	wResp, doErr := hc.Do(wReq)
	if doErr != nil {
		return nil
	}
	raw, rErr := io.ReadAll(io.LimitReader(wResp.Body, maxFreshnessLookupBytes))
	_ = wResp.Body.Close()
	if rErr != nil || wResp.StatusCode != http.StatusOK {
		return nil
	}
	var wit protocol.FragmentFreshnessWitness
	if json.Unmarshal(raw, &wit) != nil || wit.BatchN != wantBatchN {
		return nil
	}
	return &wit
}

// FreshnessOverlayOptions configures CheckFreshnessWithUTXOBackstop.
type FreshnessOverlayOptions struct {
	HubURLs           []string
	ShardTag          string
	OldBatchN         int64
	OldLeafHex        string
	AnchorTxID        string
	AnchorVout        uint32
	Network           string
	SpendOpts         chain.SpendCheckOptions
	IncludeLatestUTXO bool
	SkipUTXOBackstop  bool
	MaxUTXOHops       int
	Tracker           chaintracker.ChainTracker
	OfflineStructural bool
}

func utxoSnapshotFromResolved(res *chain.LatestAnchorUTXO) *verifycore.AnchorUTXOSnapshot {
	if res == nil {
		return nil
	}
	snap := &verifycore.AnchorUTXOSnapshot{
		TxID:               res.TxID,
		OutputIndex:        res.OutputIndex,
		Unspent:            res.Unspent,
		Hops:               res.Hops,
		ClosedOrReanchored: res.ClosedOrReanchored,
		Truncated:          res.Truncated,
	}
	if res.State != nil {
		snap.OwnerPub = res.State.OwnerPub
		snap.N = res.State.N
		snap.Size = res.State.Size
		snap.R = core.ToHex(res.State.R)
		snap.Rp = core.ToHex(res.State.Rp)
		snap.StateHash = core.ToHex(res.State.StateHash)
		snap.MmrRoot = core.ToHex(res.State.MmrRoot)
	}
	return snap
}

func runUTXOBackstop(ctx context.Context, opts FreshnessOverlayOptions, startTxID string, startVout uint32) (*verifycore.AnchorUTXOSnapshot, *bool) {
	txid := strings.TrimSpace(startTxID)
	if opts.SkipUTXOBackstop || len(txid) != 64 || strings.EqualFold(strings.TrimSpace(opts.Network), "memory") {
		return nil, nil
	}
	netName := strings.TrimSpace(opts.Network)
	if netName == "" {
		netName = "main"
	}
	res, err := chain.ResolveLatestAnchorUTXO(ctx, netName, txid, startVout, opts.SpendOpts, opts.MaxUTXOHops)
	if err != nil || res == nil {
		return nil, nil
	}
	snap := utxoSnapshotFromResolved(res)
	if strings.EqualFold(res.TxID, txid) && res.OutputIndex == startVout {
		unspent := res.Unspent
		return snap, &unspent
	}
	// Walked past startTxID, so the original outpoint was definitely spent.
	unspent := false
	return snap, &unspent
}

func selectBestAnchorHead(ctx context.Context, hc *http.Client, hubURLs []string, shardTag string) (*bstack.AnchorHeadAd, string) {
	if len(hubURLs) == 0 || len(strings.TrimSpace(shardTag)) != 64 {
		return nil, ""
	}
	var best *bstack.AnchorHeadAd
	conflictTx := ""
	qBody, _ := json.Marshal(map[string]any{
		"service": "ls_nektar",
		"query":   map[string]any{"kind": string(bstack.KindAnchorHead), "shardTag": shardTag, "limit": 5},
	})
	for _, hub := range hubURLs {
		for _, ad := range queryHubAnchorHeads(ctx, hc, hub, qBody) {
			if !strings.EqualFold(ad.ShardTag, shardTag) {
				continue
			}
			if best == nil || ad.BatchN > best.BatchN {
				cp := ad
				best = &cp
				conflictTx = ""
			} else if ad.BatchN == best.BatchN && !strings.EqualFold(ad.AnchorTxID, best.AnchorTxID) {
				conflictTx = ad.AnchorTxID
			}
		}
	}
	return best, conflictTx
}

// CheckFreshnessWithUTXOBackstop combines Overlay Hub anchor_head discovery with a bounded
// singleton NektarAnchor UTXO walk when Hubs are unreachable, report the same batchN as the
// fragment, or when IncludeLatestUTXO is requested.
func CheckFreshnessWithUTXOBackstop(ctx context.Context, opts FreshnessOverlayOptions) verifycore.FreshnessVerdict {
	hc := &http.Client{Timeout: 8 * time.Second}
	best, conflictTx := selectBestAnchorHead(ctx, hc, opts.HubURLs, opts.ShardTag)
	in := verifycore.FreshnessCheckInput{
		OldBatchN:          opts.OldBatchN,
		OldLeafHex:         opts.OldLeafHex,
		ConflictingTipTxID: conflictTx,
		Tracker:            opts.Tracker,
		OfflineStructural:  opts.OfflineStructural,
	}
	oldN := uint64(max(opts.OldBatchN, int64(0))) //nolint:gosec // G115: clamped non-negative
	if opts.IncludeLatestUTXO || best == nil || best.BatchN == oldN {
		startTx, startVout := opts.AnchorTxID, opts.AnchorVout
		if opts.IncludeLatestUTXO && best != nil && len(strings.TrimSpace(best.AnchorTxID)) == 64 && best.BatchN > oldN {
			startTx, startVout = best.AnchorTxID, best.AnchorVout
		}
		if snap, unspent := runUTXOBackstop(ctx, opts, startTx, startVout); snap != nil {
			in.LatestUTXO = snap
			if strings.EqualFold(startTx, opts.AnchorTxID) && startVout == opts.AnchorVout {
				in.OldOutpointUnspent = unspent
			}
		}
	}
	if best == nil {
		return verifycore.VerifyFragmentFreshness(ctx, in)
	}
	tipBatchN := int64(min(best.BatchN, uint64(1<<62-1)))
	in.Tip = &verifycore.FreshnessTipAnchor{
		ShardTag:          best.ShardTag,
		BatchN:            tipBatchN,
		AnchorTxID:        best.AnchorTxID,
		BlockHeight:       int64(min(best.BlockHeight, uint64(1<<62-1))),
		StateHash:         best.StateHash,
		MmrRoot:           best.MmrRoot,
		SupersededSMTRoot: best.SupersededSMTRoot,
		AnchorBEEF:        best.AnchorBEEF,
	}
	if wit := fetchFreshnessWitness(ctx, hc, best.WitnessURL, opts.ShardTag, opts.OldLeafHex, tipBatchN); wit != nil {
		in.SMTProof = wit.SMTProof
		in.ReplacementSeq = wit.ReplacementSeq
		in.ReplacementLeafHex = wit.ReplacementLeaf
	}
	return verifycore.VerifyFragmentFreshness(ctx, in)
}
