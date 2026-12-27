package judge

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/memengine"
	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar-core/sysutil"
)

const companionSpaceShardPrefix = "memspace:"

type companionSpaceHead struct {
	Space      string `json:"space"`
	HeadCommit string `json:"headCommit"`
}

type companionExportPayload struct {
	Space        string            `json:"space"`
	BaseCommit   string            `json:"baseCommit,omitempty"`
	HeadCommit   string            `json:"headCommit"`
	CommitCount  int               `json:"commitCount"`
	MaxLevel     int               `json:"maxLevel"`
	DomainsByHDP map[string]string `json:"domainsByHdp,omitempty"`
	PacketB64        string            `json:"packetB64"`
	LegacyCapsuleB64 string            `json:"capsuleB64,omitempty"`
}

type companionImportResponse struct {
	OK         bool   `json:"ok"`
	Error      string `json:"error,omitempty"`
	HeadCommit string `json:"headCommit,omitempty"`
	Result     struct {
		ImportedCommits  int    `json:"importedCommits"`
		ImportedFrags    int    `json:"importedFragments"`
		QuarantineBranch string `json:"quarantineBranch,omitempty"`
	} `json:"result"`
}

func isCompanionSpaceShard(wireShard string) bool {
	return strings.HasPrefix(strings.TrimSpace(wireShard), companionSpaceShardPrefix)
}

func parseCompanionSpaceShard(wireShard string) (string, bool) {
	sp, ok := strings.CutPrefix(strings.TrimSpace(wireShard), companionSpaceShardPrefix)
	sp = strings.TrimSpace(sp)
	if !ok || sp == "" || memengine.IsSystemShard(sp) {
		return "", false
	}
	return sp, true
}

// SetCompanionEndpoint binds an explicit loopback nektar-memory companion URL & bearer token
// (used by multi-device integration tests running multiple isolated companion instances).
func (w *SyncWorker) SetCompanionEndpoint(baseURL, bearerToken string) {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.companionURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	w.companionToken = strings.TrimSpace(bearerToken)
	w.mu.Unlock()
}

func (w *SyncWorker) resolveCompanionEndpoint() (baseURL, token string, ok bool) {
	if w == nil || w.svc == nil || w.svc.Chain() == nil {
		return "", "", false
	}
	w.mu.RLock()
	explicitURL := w.companionURL
	explicitTok := w.companionToken
	w.mu.RUnlock()
	if explicitURL != "" {
		if !sysutil.IsLoopbackEndpointURL(explicitURL) {
			return "", "", false
		}
		return explicitURL, explicitTok, true
	}
	if os.Getenv("NEKTAR_NO_MEMORY") == "1" || os.Getenv("NEKTAR_NO_COMPANION") == "1" {
		return "", "", false
	}
	netName := protocol.NormalizeNetwork(w.svc.Chain().Network())
	if netName == "memory" {
		return "", "", false
	}
	addr := "http://127.0.0.1:18422"
	sub := "main"
	if netName == "testnet" {
		addr = "http://127.0.0.1:18432"
		sub = "test"
	}
	tok := strings.TrimSpace(os.Getenv("NEKTAR_MEMORY_TOKEN"))
	if tok == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if raw, rErr := os.ReadFile(filepath.Join(home, ".nektar-memory", sub, "http-token")); rErr == nil {
				tok = strings.TrimSpace(string(raw))
			}
		}
	}
	return addr, tok, true
}

func (w *SyncWorker) doCompanionJSON(ctx context.Context, timeout time.Duration, method, path string, reqBody, out any) error {
	baseURL, tok, ok := w.resolveCompanionEndpoint()
	if !ok {
		return errCompanionUnavailable
	}
	var rdr io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(raw)
	}
	cCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(cCtx, method, baseURL+path, rdr)
	if err != nil {
		return err
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	hc := &http.Client{Timeout: timeout}
	resp, err := hc.Do(req) //nolint:gosec // verified loopback by core.IsLoopbackEndpointURL
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 48<<20))
	if resp.StatusCode >= 400 {
		var eObj struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(raw, &eObj)
		if eObj.Error != "" {
			return fmt.Errorf("companion %s: %s", path, eObj.Error)
		}
		return fmt.Errorf("companion %s: HTTP %d", path, resp.StatusCode)
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

var errCompanionUnavailable = fmt.Errorf("companion unavailable")

func (w *SyncWorker) listCompanionSpaceHeads(ctx context.Context) []companionSpaceHead {
	var wrap struct {
		Spaces []companionSpaceHead `json:"spaces"`
	}
	if err := w.doCompanionJSON(ctx, 1200*time.Millisecond, http.MethodGet, "/v1/sync/spaces", nil, &wrap); err != nil {
		return nil
	}
	return wrap.Spaces
}

func (w *SyncWorker) companionHasHead(ctx context.Context, space, commitHash string) bool {
	want := strings.TrimSpace(commitHash)
	if want == "" {
		return false
	}
	for _, s := range w.listCompanionSpaceHeads(ctx) {
		if s.Space == space && s.HeadCommit == want {
			return true
		}
	}
	return false
}

func (w *SyncWorker) exportCompanionSpaceChunks(ctx context.Context, space, sinceCommit string) ([]bstack.SyncDeltaEnvelope, string, bool, error) {
	wireShard := companionSpaceShardPrefix + space
	w.mu.RLock()
	if w.cfg == nil || w.cfg.GroupID == "" || w.cfg.IsShardExcluded(wireShard) || w.cfg.IsShardExcluded(space) {
		w.mu.RUnlock()
		return nil, "", false, nil
	}
	incLocked := w.cfg.IncludeLockedVault
	devID := w.cfg.LocalDeviceID
	devLabel := w.cfg.LocalLabel
	w.mu.RUnlock()

	var wrap struct {
		Payload companionExportPayload `json:"payload"`
	}
	err := w.doCompanionJSON(ctx, 20*time.Second, http.MethodPost, "/v1/sync/export", map[string]any{
		"space":              space,
		"sinceCommit":        sinceCommit,
		"includeLockedVault": incLocked,
	}, &wrap)
	if err != nil {
		return nil, "", false, err
	}
	pl := wrap.Payload
	b64 := strings.TrimSpace(pl.PacketB64)
	if b64 == "" {
		b64 = strings.TrimSpace(pl.LegacyCapsuleB64)
	}
	if pl.CommitCount == 0 || pl.HeadCommit == "" || b64 == "" {
		return nil, "", false, nil
	}
	rawCap, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(rawCap) == 0 {
		return nil, "", false, err
	}
	chunks, _, _, err := bstack.EncodeSyncShardChunks(bstack.SyncDeltaEnvelope{
		Kind:        "shard_delta",
		WriterPub:   w.svc.Chain().IdentityPubHex(),
		DeviceID:    devID,
		DeviceLabel: devLabel,
		Shard:       wireShard,
		Branch:      "main",
		BaseCommit:  pl.BaseCommit,
		HeadCommit:  pl.HeadCommit,
		SentAt:      time.Now().Unix(),
	}, pl.DomainsByHDP, rawCap)
	if err != nil {
		return nil, "", false, err
	}
	return chunks, pl.HeadCommit, true, nil
}

func (w *SyncWorker) pushDirtyCompanionSpaces(ctx context.Context) (int, error) {
	heads := w.listCompanionSpaceHeads(ctx)
	if len(heads) == 0 {
		return 0, nil
	}
	pushed := 0
	var lastErr error
	for _, h := range heads {
		wireShard := companionSpaceShardPrefix + h.Space
		if w.isShardSyncing(wireShard) {
			continue
		}
		w.mu.RLock()
		if w.cfg == nil || w.cfg.IsShardExcluded(wireShard) || w.cfg.IsShardExcluded(h.Space) {
			w.mu.RUnlock()
			continue
		}
		lastPushed := w.cfg.LastPushedCommit[wireShard]
		w.mu.RUnlock()
		if h.HeadCommit == "" || h.HeadCommit == lastPushed {
			continue
		}
		chunks, head, ok, err := w.exportCompanionSpaceChunks(ctx, h.Space, lastPushed)
		if err != nil {
			lastErr = err
			continue
		}
		if !ok || len(chunks) == 0 {
			continue
		}
		if err := w.pushEnvelopeBatch(ctx, chunks, chunks[0].TransferID, chunks[0].PayloadBytes); err != nil {
			lastErr = err
			continue
		}
		w.mu.Lock()
		if w.cfg != nil {
			w.cfg.LastPushedCommit[wireShard] = head
			_ = w.saveConfigLocked()
		}
		w.lastPushAt = time.Now().Unix()
		w.mu.Unlock()
		pushed++
	}
	return pushed, lastErr
}

func (w *SyncWorker) applySyncedCompanionSpaceDelta(ctx context.Context, space string, env bstack.SyncDeltaEnvelope) (string, *SyncConflict) {
	wireShard := companionSpaceShardPrefix + space
	w.mu.RLock()
	excluded := w.cfg != nil && (w.cfg.IsShardExcluded(wireShard) || w.cfg.IsShardExcluded(space))
	incLocked := w.cfg != nil && w.cfg.IncludeLockedVault
	_, alreadyRejected := w.rejectedCommits[wireShard+"|"+env.HeadCommit]
	w.mu.RUnlock()
	if excluded || alreadyRejected {
		return "", nil
	}
	if env.HeadCommit != "" && w.companionHasHead(ctx, space, env.HeadCommit) {
		return "", nil
	}

	endSync := w.beginShardSync(wireShard)
	defer endSync()

	domains, capRaw, complete, err := w.chunkAsm.Accept(env)
	if err != nil {
		w.setLastError(fmt.Sprintf("sync assemble %s: %v", wireShard, err))
		return "", nil
	}
	if !complete {
		return "", nil
	}

	var impResp companionImportResponse
	err = w.doCompanionJSON(ctx, 25*time.Second, http.MethodPost, "/v1/sync/import", map[string]any{
		"space":              space,
		"packetB64":         base64.StdEncoding.EncodeToString(capRaw),
		"domainsByHdp":       domains,
		"includeLockedVault": incLocked,
	}, &impResp)
	if err != nil {
		if errors.Is(err, errCompanionUnavailable) {
			return "", nil
		}
		c := SyncConflict{Shard: wireShard, Reason: err.Error(), OccurredAt: time.Now().Unix()}
		w.rememberRejectedCommit(wireShard, env.HeadCommit, c.Reason)
		w.recordConflict(c)
		return "", &c
	}
	if impResp.Result.QuarantineBranch != "" {
		c := SyncConflict{
			Shard:            wireShard,
			QuarantineBranch: impResp.Result.QuarantineBranch,
			Reason:           fmt.Sprintf("concurrent memory edit conflict quarantined on branch %s", impResp.Result.QuarantineBranch),
			OccurredAt:       time.Now().Unix(),
		}
		w.recordConflict(c)
		return "", &c
	}
	if env.HeadCommit != "" && impResp.HeadCommit == env.HeadCommit {
		w.mu.Lock()
		if w.cfg != nil {
			w.cfg.LastPushedCommit[wireShard] = env.HeadCommit
			_ = w.saveConfigLocked()
		}
		w.mu.Unlock()
	}
	if w.onEvent != nil {
		w.onEvent("sync_applied")
	}
	return wireShard, nil
}
