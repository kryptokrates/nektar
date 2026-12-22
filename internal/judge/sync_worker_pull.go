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
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"
)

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

func (w *SyncWorker) processPulledFrame(ctx context.Context, localPub string, frame hub.SyncRingFrame) (appliedShard string, conflict *SyncConflict, hello bool) {
	w.mu.RLock()
	alreadyApplied := w.cfg != nil && w.cfg.AppliedFrames[frame.FrameHash] > 0
	localDevID := ""
	if w.cfg != nil {
		localDevID = w.cfg.LocalDeviceID
	}
	w.mu.RUnlock()
	if alreadyApplied {
		return "", nil, false
	}
	wireBytes, dErr := base64.StdEncoding.DecodeString(frame.CiphertextB64)
	if dErr != nil {
		return "", nil, false
	}
	w.mu.RLock()
	env, oErr := w.cfg.OpenSyncEnvelope(wireBytes, frame.WriterPub)
	w.mu.RUnlock()
	if oErr != nil {
		log.Printf("sync: skipped frame seq=%d from %s: %v", frame.Seq, frame.WriterPub, oErr)
		return "", nil, false
	}
	if (env.DeviceID != "" && localDevID != "" && strings.EqualFold(env.DeviceID, localDevID)) ||
		(env.DeviceID == "" && strings.EqualFold(frame.WriterPub, localPub)) {
		w.markApplied(frame.FrameHash)
		return "", nil, false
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
		appliedShard, conflict = w.applySyncedShardDelta(ctx, env)
	}
	w.markApplied(frame.FrameHash)
	return appliedShard, conflict, hello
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
			w.recordPullSuccess(hubURL, since)
			return sum, helloReceived, nil
		}

		maxSeq := since
		for _, frame := range pRes.Frames {
			if frame.Seq > maxSeq {
				maxSeq = frame.Seq
			}
			sum.pulled++
			sh, conf, isHello := w.processPulledFrame(ctx, localPub, frame)
			if isHello {
				helloReceived = true
			}
			if conf != nil {
				sum.conflicts = append(sum.conflicts, *conf)
			} else if sh != "" {
				sum.appliedShards = append(sum.appliedShards, sh)
			}
		}

		w.recordPullSuccess(hubURL, maxSeq)
		if len(pRes.Frames) < syncPullPageLimit {
			return sum, helloReceived, nil
		}
	}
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

func (w *SyncWorker) applySyncedShardDelta(ctx context.Context, env bstack.SyncDeltaEnvelope) (appliedShard string, conflict *SyncConflict) {
	w.applyMu.Lock()
	defer w.applyMu.Unlock()

	shard := strings.TrimSpace(env.Shard)
	if space, isComp := parseCompanionSpaceShard(shard); isComp {
		return w.applySyncedCompanionSpaceDelta(ctx, space, env)
	}
	if shard == "" || memengine.IsSystemShard(shard) {
		return "", nil
	}
	w.mu.RLock()
	excluded := w.cfg != nil && w.cfg.IsShardExcluded(shard)
	w.mu.RUnlock()
	if excluded {
		return "", nil
	}

	// Skip if our local Git DAG already contains env.HeadCommit (including as an ancestor of a newer main!).
	if env.HeadCommit != "" {
		if br, bErr := w.svc.DB().GetMemBranch(shard, "main"); bErr == nil && br.HeadCommit == env.HeadCommit {
			return "", nil
		}
		if c, cErr := w.svc.DB().GetMemCommit(env.HeadCommit); cErr == nil && c.Repo == shard {
			return "", nil
		}
		rejKey := shard + "|" + env.HeadCommit
		w.mu.RLock()
		_, alreadyRejected := w.rejectedCommits[rejKey]
		w.mu.RUnlock()
		if alreadyRejected {
			return "", nil
		}
	}

	// Suppress EventBus echo strictly for this shard while applying its remote capsule so we never
	// ping-pong imported commits back AND never drop concurrent local edits to other shards or policies!
	endSync := w.beginShardSync(shard)
	defer endSync()

	domains, capRaw, complete, err := w.chunkAsm.Accept(env)
	if err != nil {
		w.setLastError(fmt.Sprintf("sync assemble %s: %v", shard, err))
		return "", nil
	}
	if !complete {
		// Multi-chunk transfer still arriving; chunk persisted cleanly in sync-staging.
		return "", nil
	}

	impRes, err := w.svc.ImportOwnerSyncCapsule(ctx, capRaw, shard, domains)
	if err != nil {
		c := SyncConflict{Shard: shard, Reason: err.Error(), OccurredAt: time.Now().Unix()}
		w.rememberRejectedCommit(shard, env.HeadCommit, c.Reason)
		w.recordConflict(c)
		return "", &c
	}
	if impRes.QuarantineBranch != "" {
		c := SyncConflict{
			Shard:            shard,
			QuarantineBranch: impRes.QuarantineBranch,
			Reason:           fmt.Sprintf("concurrent edit conflict quarantined on branch %s", impRes.QuarantineBranch),
			OccurredAt:       time.Now().Unix(),
		}
		w.recordConflict(c)
		return "", &c
	}

	if _, rbErr := w.svc.RebuildLawBookIndex(ctx, shard); rbErr != nil {
		c := SyncConflict{
			Shard:      shard,
			Reason:     rbErr.Error(),
			OccurredAt: time.Now().Unix(),
		}
		w.rememberRejectedCommit(shard, env.HeadCommit, c.Reason)
		w.recordConflict(c)
		return "", &c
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
	return shard, nil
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
