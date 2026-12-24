package judge

import (
	"bufio"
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
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/protocol"
)

func resetDebounceTimer(timer **time.Timer, timerC *<-chan time.Time) {
	if *timer == nil {
		*timer = time.NewTimer(syncPushDebounce)
		*timerC = (*timer).C
		return
	}
	if !(*timer).Stop() {
		select {
		case <-(*timer).C:
		default:
		}
	}
	(*timer).Reset(syncPushDebounce)
}

func (w *SyncWorker) flushPendingPush(ctx context.Context, pendingShards map[string]struct{}, policyDirty bool) (deferred bool, policyStillDirty bool) {
	policyStillDirty = policyDirty
	for sh := range pendingShards {
		if w.isShardSyncing(sh) {
			deferred = true
			continue
		}
		pushCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
		if _, err := w.pushShardDelta(pushCtx, sh); err != nil {
			w.setLastError(err.Error())
			deferred = true // retain shard in pendingShards for retry
		} else {
			delete(pendingShards, sh)
		}
		cancel()
	}
	if policyDirty {
		pushCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		if err := w.pushPolicySync(pushCtx); err != nil {
			w.setLastError(err.Error())
			deferred = true // retain policyDirty for retry
		} else {
			policyStillDirty = false
		}
		cancel()
	}
	return deferred, policyStillDirty
}

func (w *SyncWorker) runEventPushLoop(ctx context.Context) {
	if w.svc == nil || w.svc.EventBus() == nil {
		return
	}
	sub := w.svc.EventBus().Subscribe([]string{"shard:*", "policy:*"}, 128)
	defer sub.Close()

	pendingShards := make(map[string]struct{})
	policyDirty := false
	var timer *time.Timer
	var timerC <-chan time.Time
	compTick := time.NewTicker(4 * time.Second)
	defer func() {
		compTick.Stop()
		if timer != nil {
			timer.Stop()
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-sub.Events():
			if !ok {
				return
			}
			if strings.HasPrefix(ev.Topic, "policy:") && ev.Kind == "policy_committed" {
				if w.syncingPolicy.Load() > 0 {
					continue
				}
				policyDirty = true
				resetDebounceTimer(&timer, &timerC)
				continue
			}
			if sh, okSh := strings.CutPrefix(ev.Topic, "shard:"); okSh && ev.Kind == "fragment_committed" && sh != "" && !memengine.IsSystemShard(sh) {
				// Never drop shard events even while an inbound sync is in flight!
				// flushPendingPush defers any currently-syncing shard, and pushShardDelta's
				// `br.HeadCommit == lastPushed` check eliminates pure echoes losslessly.
				pendingShards[sh] = struct{}{}
				resetDebounceTimer(&timer, &timerC)
			}
		case sh := <-w.dirtyCh:
			if sh != "" && !memengine.IsSystemShard(sh) {
				pendingShards[sh] = struct{}{}
				resetDebounceTimer(&timer, &timerC)
			}
		case <-w.policyDirtyCh:
			policyDirty = true
			resetDebounceTimer(&timer, &timerC)
		case <-compTick.C:
			pCtx, pCancel := context.WithTimeout(ctx, 15*time.Second)
			_, _ = w.pushDirtyCompanionSpaces(pCtx)
			pCancel()
		case <-timerC:
			timerC = nil
			timer = nil
			deferred, stillDirty := w.flushPendingPush(ctx, pendingShards, policyDirty)
			policyDirty = stillDirty
			if deferred {
				resetDebounceTimer(&timer, &timerC)
			}
		}
	}
}

func (w *SyncWorker) isShardSyncing(shard string) bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.syncingShards[shard] > 0
}

func (w *SyncWorker) beginShardSync(shard string) func() {
	w.mu.Lock()
	w.syncingShards[shard]++
	w.mu.Unlock()
	return func() {
		w.mu.Lock()
		if w.syncingShards[shard] <= 1 {
			delete(w.syncingShards, shard)
		} else {
			w.syncingShards[shard]--
		}
		w.mu.Unlock()
	}
}

func (w *SyncWorker) runSSELoop(ctx context.Context) {
	backoff := time.Second
	hubIdx := 0

	for {
		if ctx.Err() != nil {
			return
		}
		w.mu.RLock()
		if w.cfg == nil || w.cfg.GroupID == "" || len(w.cfg.HubURLs) == 0 {
			w.mu.RUnlock()
			return
		}
		hubs := append([]string(nil), w.cfg.HubURLs...)
		groupTag := w.cfg.GroupTag
		w.mu.RUnlock()

		hubURL := hubs[hubIdx%len(hubs)]
		hubIdx++

		// Always pull catch-up before/on every SSE connect (unless strictly zero-Hub p2p mode).
		w.mu.RLock()
		isP2POnly := w.cfg != nil && bstack.NormalizeSyncTransport(w.cfg.Transport) == bstack.SyncTransportP2P
		w.mu.RUnlock()
		if !isP2POnly {
			pullCtx, pullCancel := context.WithTimeout(ctx, 25*time.Second)
			if _, pullErr := w.pullCatchUpFromHub(pullCtx, hubURL); pullErr != nil && ctx.Err() == nil && !errors.Is(pullErr, context.Canceled) {
				w.setLastError(pullErr.Error())
			}
			pullCancel()
		}

		err := w.consumeSSEHub(ctx, hubURL, groupTag)
		w.mu.Lock()
		w.sseConnected = false
		if err != nil && ctx.Err() == nil {
			w.lastError = err.Error()
		}
		w.mu.Unlock()
		if ctx.Err() != nil {
			return
		}

		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, syncMaxBackoff)
	}
}

func (w *SyncWorker) handleSSEWakeup(ctx context.Context, hubURL, localPub, evData string) {
	var wk hub.SSEWakeupEvent
	if json.Unmarshal([]byte(evData), &wk) != nil {
		return
	}
	if wk.Writer != "" && strings.EqualFold(wk.Writer, localPub) {
		w.mu.RLock()
		hasSamePubSibling := w.hasSamePubSiblingLocked(localPub)
		w.mu.RUnlock()
		if !hasSamePubSibling {
			if wk.Seq == 0 {
				return
			}
			w.mu.Lock()
			if w.cfg != nil && wk.Seq == w.cfg.LastPulledSeq[hubURL]+1 {
				w.cfg.LastPulledSeq[hubURL] = wk.Seq
				_ = w.saveConfigLocked()
			}
			w.mu.Unlock()
			return
		}
	}
	// Instant Hub first-contact ICE signaling knock ("rdv:<writerPub>") -> punch direct QUIC!
	if strings.HasPrefix(wk.Hash, "rdv:") {
		if mesh := w.P2PMesh(); mesh != nil {
			mesh.TriggerRendezvous()
		}
		return
	}
	w.mu.RLock()
	isP2POnly := w.cfg != nil && bstack.NormalizeSyncTransport(w.cfg.Transport) == bstack.SyncTransportP2P
	w.mu.RUnlock()
	if isP2POnly {
		return
	}
	pCtx, pCancel := context.WithTimeout(ctx, 25*time.Second)
	if _, pErr := w.pullCatchUpFromHub(pCtx, hubURL); pErr != nil && ctx.Err() == nil && !errors.Is(pErr, context.Canceled) {
		w.setLastError(pErr.Error())
	}
	pCancel()
}

func (w *SyncWorker) startSSEFallbackPoller(ctx context.Context, hubURL string) context.CancelFunc {
	pollCtx, pollCancel := context.WithCancel(ctx)
	w.loopWG.Add(1)
	go func() {
		defer w.loopWG.Done()
		t := time.NewTicker(syncPollFallbackPeriod)
		defer t.Stop()
		for {
			select {
			case <-pollCtx.Done():
				return
			case <-t.C:
				cCtx, cCancel := context.WithTimeout(pollCtx, 20*time.Second)
				_, _ = w.pullCatchUpFromHub(cCtx, hubURL)
				cCancel()
			}
		}
	}()
	return pollCancel
}

func (w *SyncWorker) consumeSSEHub(ctx context.Context, hubURL, groupTag string) error {
	keys := []string{"sync:" + groupTag}
	if w.svc != nil && w.svc.Chain() != nil {
		keys = append(keys, "bbox:"+w.svc.Chain().IdentityPubHex())
	}
	u := strings.TrimRight(hubURL, "/") + "/v1/events/topics?keys=" + url.QueryEscape(strings.Join(keys, ","))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	resp, err := w.sseClient.Do(req)
	if err != nil {
		return fmt.Errorf("sync SSE %s: %w", hubURL, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("sync SSE %s: HTTP %d", hubURL, resp.StatusCode)
	}

	w.mu.Lock()
	w.sseConnected = true
	w.activeHub = hubURL
	w.lastError = ""
	w.mu.Unlock()

	localPub := ""
	if w.svc != nil && w.svc.Chain() != nil {
		localPub = strings.ToLower(w.svc.Chain().IdentityPubHex())
	}

	stopPoller := w.startSSEFallbackPoller(ctx, hubURL)
	defer stopPoller()

	reader := bufio.NewReaderSize(resp.Body, 16<<10)
	var evName, evData string
	for {
		line, rErr := reader.ReadString('\n')
		if rErr != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("sync SSE read %s: %w", hubURL, rErr)
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if evName == "wakeup" && evData != "" {
				w.handleSSEWakeup(ctx, hubURL, localPub, evData)
			}
			evName, evData = "", ""
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if v, ok := strings.CutPrefix(line, "event:"); ok {
			evName = strings.TrimSpace(v)
		} else if v, ok := strings.CutPrefix(line, "data:"); ok {
			evData = strings.TrimSpace(v)
		}
	}
}

func (w *SyncWorker) authFetch() *authhttp.AuthFetch {
	if w == nil || w.svc == nil || w.svc.Chain() == nil || w.svc.Chain().WalletInterface() == nil {
		return nil
	}
	capped := cappedSyncPaymentWallet{
		Interface: w.svc.Chain().WalletInterface(),
		maxSats:   resolveMaxSyncMailboxSats(),
	}
	return authhttp.New(capped, authhttp.WithHttpClient(w.httpClient))
}

func (w *SyncWorker) pushAllDirty(ctx context.Context) (int, error) {
	if w.svc == nil || w.svc.DB() == nil {
		return 0, nil
	}
	shards, err := w.svc.DB().ListShards()
	if err != nil {
		return 0, err
	}
	pushed := 0
	var lastErr error
	for _, sh := range shards {
		if memengine.IsSystemShard(sh) {
			continue
		}
		didPush, pErr := w.pushShardDelta(ctx, sh)
		if pErr != nil {
			lastErr = pErr
			continue
		}
		if didPush {
			pushed++
		}
	}
	if cPushed, cErr := w.pushDirtyCompanionSpaces(ctx); cPushed > 0 || (cErr != nil && !errors.Is(cErr, errCompanionUnavailable)) {
		pushed += cPushed
		if cErr != nil && lastErr == nil {
			lastErr = cErr
		}
	}
	if pErr := w.pushPolicySync(ctx); pErr != nil && lastErr == nil {
		lastErr = pErr
	}
	return pushed, lastErr
}

func (w *SyncWorker) pushShardDelta(ctx context.Context, shard string) (bool, error) {
	w.mu.RLock()
	if w.cfg == nil || w.cfg.GroupID == "" || w.cfg.IsShardExcluded(shard) {
		w.mu.RUnlock()
		return false, nil
	}
	lastPushed := w.cfg.LastPushedCommit[shard]
	devID := w.cfg.LocalDeviceID
	devLabel := w.cfg.LocalLabel
	w.mu.RUnlock()

	br, _ := w.svc.DB().GetMemBranch(shard, "main")
	if br.HeadCommit == "" || br.HeadCommit == lastPushed {
		return false, nil
	}

	expRes, domains, rawCap, err := w.svc.ExportOwnerSyncCapsule(ctx, shard, "main", lastPushed)
	if err != nil {
		// If lastPushed commit no longer found (e.g. compaction), fall back to full export.
		expRes, domains, rawCap, err = w.svc.ExportOwnerSyncCapsule(ctx, shard, "main", "")
		if err != nil {
			return false, fmt.Errorf("sync export %s: %w", shard, err)
		}
	}
	if expRes.CommitCount == 0 || len(rawCap) == 0 {
		return false, nil
	}

	// Single unified chunked streaming path for every size (500 B -> 1 chunk; 32 MiB -> N chunks):
	// zero 180 KiB cliff, zero CHIRP overflow, identical wire format over Direct P2P QUIC and Hub Mailboxes.
	chunks, transferID, totalBytes, err := bstack.EncodeSyncShardChunks(bstack.SyncDeltaEnvelope{
		Kind:        "shard_delta",
		WriterPub:   w.svc.Chain().IdentityPubHex(),
		DeviceID:    devID,
		DeviceLabel: devLabel,
		Shard:       shard,
		Branch:      "main",
		BaseCommit:  expRes.BaseCommit,
		HeadCommit:  expRes.HeadCommit,
		SentAt:      time.Now().Unix(),
	}, domains, rawCap)
	if err != nil {
		return false, fmt.Errorf("sync chunk %s: %w", shard, err)
	}

	if err := w.pushEnvelopeBatch(ctx, chunks, transferID, totalBytes); err != nil {
		return false, err
	}
	w.mu.Lock()
	if w.cfg != nil {
		w.cfg.LastPushedCommit[shard] = expRes.HeadCommit
		_ = w.saveConfigLocked()
	}
	w.lastPushAt = time.Now().Unix()
	w.mu.Unlock()
	return true, nil
}

func (w *SyncWorker) pushPolicySync(ctx context.Context) error {
	dag := w.svc.PolicyDAG()
	if dag == nil {
		return nil
	}
	root := dag.RootHex()
	w.mu.RLock()
	if w.cfg == nil || w.cfg.GroupID == "" || w.cfg.PolicyHash == root {
		w.mu.RUnlock()
		return nil
	}
	devID := w.cfg.LocalDeviceID
	devLabel := w.cfg.LocalLabel
	w.mu.RUnlock()

	env := bstack.SyncDeltaEnvelope{
		Kind:        "policy_sync",
		WriterPub:   w.svc.Chain().IdentityPubHex(),
		DeviceID:    devID,
		DeviceLabel: devLabel,
		PolicyName:  "default",
		PolicyRules: dag.Rules(),
		SentAt:      time.Now().Unix(),
	}
	if err := w.pushEnvelope(ctx, env); err != nil {
		return err
	}
	w.mu.Lock()
	if w.cfg != nil {
		w.cfg.PolicyHash = root
		_ = w.saveConfigLocked()
	}
	w.lastPushAt = time.Now().Unix()
	w.mu.Unlock()
	return nil
}

func (w *SyncWorker) pushDeviceHello(ctx context.Context) error {
	w.mu.RLock()
	if w.cfg == nil || w.cfg.GroupID == "" {
		w.mu.RUnlock()
		return nil
	}
	devID := w.cfg.LocalDeviceID
	devLabel := w.cfg.LocalLabel
	w.mu.RUnlock()

	return w.pushEnvelope(ctx, bstack.SyncDeltaEnvelope{
		Kind:        "device_hello",
		WriterPub:   w.svc.Chain().IdentityPubHex(),
		DeviceID:    devID,
		DeviceLabel: devLabel,
		SentAt:      time.Now().Unix(),
	})
}

func (w *SyncWorker) pushEnvelope(ctx context.Context, env bstack.SyncDeltaEnvelope) error {
	return w.pushEnvelopeBatch(ctx, []bstack.SyncDeltaEnvelope{env}, "", 0)
}

func (w *SyncWorker) pushEnvelopeBatch(ctx context.Context, envs []bstack.SyncDeltaEnvelope, transferID string, totalBytes int) error {
	if len(envs) == 0 {
		return nil
	}
	w.mu.RLock()
	if w.cfg == nil || w.cfg.GroupID == "" {
		w.mu.RUnlock()
		return errors.New("sync: device is not paired")
	}
	transport := bstack.NormalizeSyncTransport(w.cfg.Transport)
	groupTag := w.cfg.GroupTag
	hubs := append([]string(nil), w.cfg.HubURLs...)
	mesh := w.p2pMesh
	w.mu.RUnlock()

	// Step 1: Direct-first Device-to-Device P2P GASP over QUIC (0 sats, 0 bytes on Hub!).
	if mesh != nil {
		delivered, allReached, _ := mesh.BroadcastEnvelopes(ctx, envs)
		if transport == bstack.SyncTransportP2P {
			// Strictly zero-Hub mode: never push data frames to Hub mailbox; sleeping peers converge
			// asynchronously via GASP_DIGEST as soon as they reconnect.
			if len(delivered) == 0 {
				mesh.NotifyLocalChange(ctx)
			}
			return nil
		}
		if transport == bstack.SyncTransportAuto && allReached {
			return nil
		}
	}
	if transport == bstack.SyncTransportP2P {
		return nil
	}
	if len(hubs) == 0 {
		return errors.New("sync: no Hub configured")
	}

	wires := make([][]byte, len(envs))
	w.mu.RLock()
	for i, env := range envs {
		wire, err := w.cfg.SealSyncEnvelope(env)
		if err != nil {
			w.mu.RUnlock()
			return err
		}
		wires[i] = wire
	}
	w.mu.RUnlock()

	af := w.authFetch()
	if af == nil {
		return errors.New("sync: BRC-104 wallet unavailable")
	}

	var lastErr error
	for _, hURL := range hubs {
		if pErr := w.pushChunksToHub(ctx, af, hURL, groupTag, transferID, totalBytes, wires); pErr == nil {
			return nil
		} else {
			lastErr = pErr
		}
	}
	return lastErr
}

func (w *SyncWorker) pushChunksToHub(
	ctx context.Context,
	af *authhttp.AuthFetch,
	hubURL, groupTag, transferID string,
	totalBytes int,
	wires [][]byte,
) error {
	ticket := ""
	if len(wires) > 1 && transferID != "" && totalBytes > 0 {
		t, err := w.requestHubTransferTicket(ctx, af, hubURL, groupTag, transferID, len(wires), totalBytes)
		if err != nil {
			return err
		}
		ticket = t
	}
	writerPub := w.svc.Chain().IdentityPubHex()
	for i, wire := range wires {
		reqBody := hub.SyncRingPushRequest{
			GroupTag:       groupTag,
			WriterPub:      writerPub,
			TransferID:     transferID,
			TransferTicket: ticket,
			SuppressWakeup: i < len(wires)-1,
			CiphertextB64:  base64.StdEncoding.EncodeToString(wire),
		}
		pRes, pErr := w.postSyncPush(ctx, af, hubURL, reqBody)
		if pErr != nil {
			return pErr
		}
		w.hubBytesSent.Add(uint64(len(wire)))
		w.mu.Lock()
		w.activeHub = hubURL
		if w.cfg != nil {
			if pRes.Seq == w.cfg.LastPulledSeq[hubURL]+1 {
				w.cfg.LastPulledSeq[hubURL] = pRes.Seq
			}
			w.cfg.MarkFrameApplied(pRes.FrameHash, time.Now().Unix())
			if i == len(wires)-1 {
				_ = w.saveConfigLocked()
			}
		}
		w.mu.Unlock()
	}
	return nil
}

func (w *SyncWorker) requestHubTransferTicket(
	ctx context.Context,
	af *authhttp.AuthFetch,
	hubURL, groupTag, transferID string,
	chunkCount, totalBytes int,
) (string, error) {
	u := strings.TrimRight(hubURL, "/") + "/v1/sync/transfer"
	reqObj := hub.SyncTransferRequest{
		GroupTag:   groupTag,
		TransferID: transferID,
		ChunkCount: chunkCount,
		TotalBytes: totalBytes,
	}
	for attempt := range 2 {
		body, err := json.Marshal(reqObj)
		if err != nil {
			return "", err
		}
		resp, err := af.Fetch(ctx, u, &authhttp.SimplifiedFetchRequestOptions{
			Method:  http.MethodPost,
			Headers: map[string]string{"Content-Type": "application/json"},
			Body:    body,
		})
		if err != nil {
			return "", fmt.Errorf("sync transfer %s: %w", hubURL, err)
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
		_ = resp.Body.Close()

		// Backward compatibility: older Hubs without /v1/sync/transfer gracefully fall back to per-chunk push.
		if resp.StatusCode == http.StatusNotFound {
			return "", nil
		}
		if resp.StatusCode == http.StatusCreated || resp.StatusCode == http.StatusOK {
			var out hub.SyncTransferResponse
			if err := json.Unmarshal(raw, &out); err != nil {
				return "", err
			}
			return out.TransferTicket, nil
		}
		if resp.StatusCode == http.StatusTooManyRequests && attempt == 0 {
			var powResp struct {
				PowChallenge string `json:"powChallenge"`
			}
			if json.Unmarshal(raw, &powResp) == nil && powResp.PowChallenge != "" {
				if sol, sErr := protocol.SolvePoW(powResp.PowChallenge); sErr == nil && sol != "" {
					reqObj.PoW = sol
					continue
				}
			}
		}
		return "", fmt.Errorf("sync transfer %s: HTTP %d: %s", hubURL, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return "", fmt.Errorf("sync transfer %s: retries exhausted", hubURL)
}

func (w *SyncWorker) postSyncPush(ctx context.Context, af *authhttp.AuthFetch, hubURL string, reqBody hub.SyncRingPushRequest) (hub.SyncRingPushResponse, error) {
	u := strings.TrimRight(hubURL, "/") + "/v1/sync/push"
	for attempt := range 2 {
		body, err := json.Marshal(reqBody)
		if err != nil {
			return hub.SyncRingPushResponse{}, err
		}
		resp, err := af.Fetch(ctx, u, &authhttp.SimplifiedFetchRequestOptions{
			Method:  http.MethodPost,
			Headers: map[string]string{"Content-Type": "application/json"},
			Body:    body,
		})
		if err != nil {
			return hub.SyncRingPushResponse{}, fmt.Errorf("sync push %s: %w", hubURL, err)
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		_ = resp.Body.Close()

		if resp.StatusCode == http.StatusCreated || resp.StatusCode == http.StatusOK {
			var out hub.SyncRingPushResponse
			if err := json.Unmarshal(raw, &out); err != nil {
				return hub.SyncRingPushResponse{}, err
			}
			return out, nil
		}
		if resp.StatusCode == http.StatusTooManyRequests && attempt == 0 {
			var powResp struct {
				PowChallenge string `json:"powChallenge"`
			}
			if json.Unmarshal(raw, &powResp) == nil && powResp.PowChallenge != "" {
				if sol, sErr := protocol.SolvePoW(powResp.PowChallenge); sErr == nil && sol != "" {
					reqBody.PoW = sol
					continue
				}
			}
		}
		return hub.SyncRingPushResponse{}, fmt.Errorf("sync push %s: HTTP %d: %s", hubURL, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return hub.SyncRingPushResponse{}, fmt.Errorf("sync push %s: retries exhausted", hubURL)
}
