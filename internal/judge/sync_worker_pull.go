package judge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	authhttp "github.com/bsv-blockchain/go-sdk/auth/clients/authhttp"
	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar-core/memengine"
	"github.com/kryptokrates/nektar/internal/judge/auditring"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const maxSyncPoisonFrameRetries = auditring.MaxSyncPoisonFrameRetries

type pullBatchSummary struct {
	pulled        int
	appliedShards []string
	conflicts     []SyncConflict
	activeHub     string
}

func (w *SyncWorker) pullCatchUp(ctx context.Context) (pullBatchSummary, error) {
	w.mu.RLock()
	if w.cfg == nil || len(w.cfg.HubURLs) == 0 {
		w.mu.RUnlock()
		return pullBatchSummary{}, errors.New("sync: no Hub configured")
	}
	hubs := append([]string(nil), w.cfg.HubURLs...)
	w.mu.RUnlock()

	var lastErr error
	for _, hURL := range hubs {
		sum, pErr := w.pullCatchUpFromHub(ctx, hURL)
		if pErr == nil {
			sum.activeHub = hURL
			return sum, nil
		}
		lastErr = pErr
	}
	return pullBatchSummary{}, lastErr
}

func (w *SyncWorker) fetchSyncPullPage(ctx context.Context, af *authhttp.AuthFetch, hubURL, groupTag string, since uint64) (hub.SyncRingPullResponse, error) {
	u := fmt.Sprintf("%s/v1/sync/pull?tag=%s&since=%d&limit=%d", strings.TrimRight(hubURL, "/"), url.QueryEscape(groupTag), since, syncPullPageLimit)
	resp, fErr := af.Fetch(ctx, u, &authhttp.SimplifiedFetchRequestOptions{Method: http.MethodGet})
	if fErr != nil {
		return hub.SyncRingPullResponse{}, fmt.Errorf("sync pull %s: %w", hubURL, fErr)
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 24<<20))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return hub.SyncRingPullResponse{}, fmt.Errorf("sync pull %s: HTTP %d: %s", hubURL, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var pRes hub.SyncRingPullResponse
	if jErr := json.Unmarshal(raw, &pRes); jErr != nil {
		return hub.SyncRingPullResponse{}, jErr
	}
	return pRes, nil
}

func (w *SyncWorker) hasSamePubSiblingLocked(localPub string) bool {
	if w.cfg == nil {
		return false
	}
	for _, d := range w.cfg.Devices {
		if d.RevokedAt == 0 && d.DeviceID != "" && !strings.EqualFold(d.DeviceID, w.cfg.LocalDeviceID) && strings.EqualFold(d.PubHex, localPub) {
			return true
		}
	}
	return false
}

func (w *SyncWorker) processPulledFrame(ctx context.Context, localPub string, frame hub.SyncRingFrame) (appliedShard string, conflict *SyncConflict, hello bool, retryErr error) {
	w.mu.RLock()
	alreadyApplied := w.cfg != nil && w.cfg.AppliedFrames[frame.FrameHash] > 0
	localDevID := ""
	if w.cfg != nil {
		localDevID = w.cfg.LocalDeviceID
	}
	w.mu.RUnlock()
	if alreadyApplied {
		return "", nil, false, nil
	}
	wireBytes, dErr := base64.StdEncoding.DecodeString(frame.CiphertextB64)
	if dErr != nil {
		return "", nil, false, fmt.Errorf("malformed base64 frame seq=%d: %w", frame.Seq, dErr)
	}
	w.mu.RLock()
	env, oErr := w.cfg.OpenSyncEnvelope(wireBytes, frame.WriterPub)
	w.mu.RUnlock()
	if oErr != nil {
		log.Printf("sync: skipped frame seq=%d from %s: %v", frame.Seq, frame.WriterPub, oErr)
		if strings.Contains(oErr.Error(), "no key for epoch") {
			return "", nil, false, nil
		}
		return "", nil, false, oErr
	}
	if (env.DeviceID != "" && localDevID != "" && strings.EqualFold(env.DeviceID, localDevID)) ||
		(env.DeviceID == "" && strings.EqualFold(frame.WriterPub, localPub)) {
		w.markApplied(frame.FrameHash)
		return "", nil, false, nil
	}
	w.mu.Lock()
	if w.cfg != nil {
		w.cfg.UpsertDevice(env.DeviceID, env.DeviceLabel, frame.WriterPub, time.Now().Unix())
	}
	w.mu.Unlock()

	switch env.Kind {
	case "device_hello":
		hello = true
	case "policy_sync":
		if len(env.PolicyRules) > 0 {
			w.applySyncedPolicy(ctx, env.PolicyName, env.PolicyRules)
		}
	case "shard_delta":
		appliedShard, conflict, retryErr = w.applySyncedShardDelta(ctx, env)
		if retryErr != nil {
			return "", nil, false, retryErr
		}
	}
	w.markApplied(frame.FrameHash)
	return appliedShard, conflict, hello, nil
}

func (w *SyncWorker) pullCatchUpFromHub(ctx context.Context, hubURL string) (pullBatchSummary, error) {
	sum, helloReceived, err := w.pullCatchUpFromHubSerialized(ctx, hubURL)
	if err != nil {
		return sum, err
	}
	if helloReceived {
		_, _ = w.pushAllDirty(ctx)
	}
	return sum, nil
}

func (w *SyncWorker) pullCatchUpFromHubSerialized(ctx context.Context, hubURL string) (pullBatchSummary, bool, error) {
	w.pullMu.Lock()
	defer w.pullMu.Unlock()

	var sum pullBatchSummary
	af := w.authFetch()
	if af == nil {
		return sum, false, errors.New("sync: BRC-104 wallet unavailable")
	}
	localPub := strings.ToLower(w.svc.Chain().IdentityPubHex())
	helloReceived := false

	for {
		w.mu.RLock()
		if w.cfg == nil || w.cfg.GroupID == "" {
			w.mu.RUnlock()
			return sum, helloReceived, nil
		}
		groupTag := w.cfg.GroupTag
		since := w.cfg.LastPulledSeq[hubURL]
		w.mu.RUnlock()

		pRes, pErr := w.fetchSyncPullPage(ctx, af, hubURL, groupTag, since)
		if pErr != nil {
			return sum, helloReceived, pErr
		}
		if len(pRes.Frames) == 0 {
			// Paper 015 §10 quiet-flow sequence heartbeat check: if Hub HeadSeq rewound below our cursor
			// (e.g. Hub ring reset), rewind local cursor to 0 once (`AppliedFrames` deduplicates in O(1)).
			if pRes.HeadSeq < since {
				w.rewindPullCursor(hubURL, pRes.HeadSeq)
				if pRes.HeadSeq > 0 {
					continue
				}
			}
			w.recordQuietHeadSeq(hubURL, pRes.HeadSeq)
			w.recordPullSuccess(hubURL, since)
			return sum, helloReceived, nil
		}

		safeSeq := since
		heldByRetry := false
		for _, frame := range pRes.Frames {
			sum.pulled++
			pkey := auditring.FrameKey(hubURL, frame.FrameHash, frame.Seq)
			sh, conf, isHello, retryErr := w.processPulledFrame(ctx, localPub, frame)
			if !w.applyPulledFrameOutcome(pkey, frame, sh, conf, retryErr, &sum) {
				heldByRetry = true
				continue
			}
			if isHello && retryErr == nil {
				helloReceived = true
			}
			if !heldByRetry && frame.Seq > safeSeq {
				safeSeq = frame.Seq
			}
		}

		w.recordQuietHeadSeq(hubURL, pRes.HeadSeq)
		w.recordPullSuccess(hubURL, safeSeq)
		if heldByRetry || len(pRes.Frames) < syncPullPageLimit {
			return sum, helloReceived, nil
		}
	}
}

func (w *SyncWorker) rewindPullCursor(hubURL string, headSeq uint64) {
	w.mu.Lock()
	if w.cfg != nil {
		w.cfg.LastPulledSeq[hubURL] = 0
		_ = w.saveConfigLocked()
	}
	if w.quietHeadSeq != nil {
		w.quietHeadSeq[hubURL] = headSeq
	}
	w.mu.Unlock()
}

func (w *SyncWorker) recordQuietHeadSeq(hubURL string, headSeq uint64) {
	w.mu.Lock()
	if w.quietHeadSeq != nil {
		w.quietHeadSeq[hubURL] = headSeq
	}
	w.mu.Unlock()
}

func (w *SyncWorker) recordPullSuccess(hubURL string, maxSeq uint64) {
	w.mu.Lock()
	if w.cfg != nil && maxSeq > w.cfg.LastPulledSeq[hubURL] {
		w.cfg.LastPulledSeq[hubURL] = maxSeq
		_ = w.saveConfigLocked()
	}
	w.lastPullAt = time.Now().Unix()
	w.activeHub = hubURL
	if len(w.conflicts) == 0 {
		w.lastError = ""
	}
	w.mu.Unlock()
}

func (w *SyncWorker) markApplied(frameHash string) {
	if frameHash == "" {
		return
	}
	w.mu.Lock()
	if w.cfg != nil {
		w.cfg.MarkFrameApplied(frameHash, time.Now().Unix())
		_ = w.saveConfigLocked()
	}
	w.mu.Unlock()
}

func (w *SyncWorker) applySyncedPolicy(ctx context.Context, name string, rules []string) {
	w.syncingPolicy.Add(1)
	defer w.syncingPolicy.Add(-1)

	dag, err := w.svc.CommitPolicy(ctx, CommitPolicyInput{Name: name, Rules: rules})
	if err != nil {
		w.setLastError("sync policy: " + err.Error())
		return
	}
	w.mu.Lock()
	if w.cfg != nil && dag != nil {
		w.cfg.PolicyHash = dag.RootHex()
		_ = w.saveConfigLocked()
	}
	w.mu.Unlock()
	if w.onEvent != nil {
		w.onEvent("sync_applied")
	}
}

func (w *SyncWorker) applySyncedShardDelta(ctx context.Context, env bstack.SyncDeltaEnvelope) (appliedShard string, conflict *SyncConflict, retryErr error) {
	w.applyMu.Lock()
	defer w.applyMu.Unlock()

	shard := strings.TrimSpace(env.Shard)
	if space, isComp := parseCompanionSpaceShard(shard); isComp {
		sh, conf := w.applySyncedCompanionSpaceDelta(ctx, space, env)
		return sh, conf, nil
	}
	if shard == "" || memengine.IsSystemShard(shard) {
		return "", nil, nil
	}
	w.mu.RLock()
	excluded := w.cfg != nil && w.cfg.IsShardExcluded(shard)
	w.mu.RUnlock()
	if excluded {
		return "", nil, nil
	}

	// Skip if our local Git DAG already contains env.HeadCommit (including as an ancestor of a newer main!).
	if env.HeadCommit != "" {
		if br, bErr := w.svc.DB().GetMemBranch(shard, "main"); bErr == nil && br.HeadCommit == env.HeadCommit {
			return "", nil, nil
		}
		if c, cErr := w.svc.DB().GetMemCommit(env.HeadCommit); cErr == nil && c.Repo == shard {
			return "", nil, nil
		}
		rejKey := shard + "|" + env.HeadCommit
		w.mu.RLock()
		_, alreadyRejected := w.rejectedCommits[rejKey]
		w.mu.RUnlock()
		if alreadyRejected {
			return "", nil, nil
		}
	}

	// Suppress EventBus echo strictly for this shard while applying its remote capsule so we never
	// ping-pong imported commits back AND never drop concurrent local edits to other shards or policies!
	endSync := w.beginShardSync(shard)
	defer endSync()

	domains, capRaw, complete, err := w.chunkAsm.Accept(env)
	if err != nil {
		w.setLastError(fmt.Sprintf("sync assemble %s: %v", shard, err))
		return "", nil, fmt.Errorf("assemble %s: %w", shard, err)
	}
	if !complete {
		// Multi-chunk transfer still arriving; chunk persisted cleanly in sync-staging.
		return "", nil, nil
	}

	impRes, err := w.svc.ImportOwnerSyncCapsule(ctx, capRaw, shard, domains)
	if err != nil {
		c := SyncConflict{Shard: shard, Reason: err.Error(), OccurredAt: time.Now().Unix()}
		w.rememberRejectedCommit(shard, env.HeadCommit, c.Reason)
		w.recordConflict(c)
		return "", &c, nil
	}
	if impRes.QuarantineBranch != "" {
		c := SyncConflict{
			Shard:            shard,
			QuarantineBranch: impRes.QuarantineBranch,
			Reason:           fmt.Sprintf("concurrent edit conflict quarantined on branch %s", impRes.QuarantineBranch),
			OccurredAt:       time.Now().Unix(),
		}
		w.recordConflict(c)
		return "", &c, nil
	}

	if _, rbErr := w.svc.RebuildLawBookIndex(ctx, shard); rbErr != nil {
		c := SyncConflict{
			Shard:      shard,
			Reason:     rbErr.Error(),
			OccurredAt: time.Now().Unix(),
		}
		w.rememberRejectedCommit(shard, env.HeadCommit, c.Reason)
		w.recordConflict(c)
		return "", &c, nil
	}

	// Only advance LastPushedCommit to env.HeadCommit when local main sits EXACTLY at
	// env.HeadCommit (pure fast-forward). Never mark a newer local descendant or fresh
	// 3-way merge commit as already pushed — remote peers have not received it yet!
	if env.HeadCommit != "" {
		if br, bErr := w.svc.DB().GetMemBranch(shard, "main"); bErr == nil && br.HeadCommit == env.HeadCommit {
			w.mu.Lock()
			if w.cfg != nil {
				w.cfg.LastPushedCommit[shard] = env.HeadCommit
				_ = w.saveConfigLocked()
			}
			w.mu.Unlock()
		}
	}
	if w.onEvent != nil {
		w.onEvent("sync_applied")
	}
	return shard, nil, nil
}

func (w *SyncWorker) rememberRejectedCommit(shard, headCommit, reason string) {
	if shard == "" || headCommit == "" {
		return
	}
	w.mu.Lock()
	if len(w.rejectedCommits) >= 256 {
		clear(w.rejectedCommits)
	}
	w.rejectedCommits[shard+"|"+headCommit] = reason
	w.mu.Unlock()
}

func (w *SyncWorker) recordConflict(c SyncConflict) {
	w.mu.Lock()
	updated := false
	for i := range w.conflicts {
		if w.conflicts[i].Shard == c.Shard && w.conflicts[i].Reason == c.Reason {
			w.conflicts[i].OccurredAt = c.OccurredAt
			w.conflicts[i].QuarantineBranch = c.QuarantineBranch
			updated = true
			break
		}
	}
	if !updated {
		w.conflicts = append(w.conflicts, c)
		if len(w.conflicts) > 32 {
			w.conflicts = w.conflicts[len(w.conflicts)-32:]
		}
	}
	w.lastError = c.Reason
	w.mu.Unlock()
	if w.onEvent != nil {
		w.onEvent("sync_conflict")
	}
}

func (w *SyncWorker) setLastError(msg string) {
	w.mu.Lock()
	w.lastError = msg
	w.mu.Unlock()
}

// applyPulledFrameOutcome handles retry/quarantine tracking and batch summary accounting; returns false while holding for retry.
func (w *SyncWorker) applyPulledFrameOutcome(pkey string, frame hub.SyncRingFrame, sh string, conf *SyncConflict, retryErr error, sum *pullBatchSummary) bool {
	if retryErr != nil {
		return w.handlePulledFrameFailure(pkey, frame, retryErr, sum)
	}
	w.poison.Clear(pkey)
	if sum != nil {
		if conf != nil {
			sum.conflicts = append(sum.conflicts, *conf)
		} else if sh != "" {
			sum.appliedShards = append(sum.appliedShards, sh)
		}
	}
	return true
}

// handlePulledFrameFailure tracks poison-frame retry strikes; returns true once quarantined (strike >= 5).
func (w *SyncWorker) handlePulledFrameFailure(pkey string, frame hub.SyncRingFrame, retryErr error, sum *pullBatchSummary) bool {
	strikes := w.poison.Bump(pkey)
	if strikes < maxSyncPoisonFrameRetries {
		w.setLastError(fmt.Sprintf("sync retry (%d/%d) frame seq=%d: %v", strikes, maxSyncPoisonFrameRetries, frame.Seq, retryErr))
		return false
	}
	w.poison.Clear(pkey)
	w.markApplied(frame.FrameHash)
	qConf := SyncConflict{
		Shard:            "sync-ring",
		QuarantineBranch: "quarantine/poison-frame",
		Reason:           fmt.Sprintf("quarantined poison sync frame seq=%d after %d failed attempts: %v", frame.Seq, strikes, retryErr),
		OccurredAt:       time.Now().Unix(),
	}
	w.recordConflict(qConf)
	if sum != nil {
		sum.conflicts = append(sum.conflicts, qConf)
	}
	return true
}
