package memory

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kryptokrates/nektar/internal/store"
	"github.com/kryptokrates/nektar/internal/vector"
)

const (
	rrfConstantK            = 60.0
	rrfWeightLexical        = 1.0
	rrfWeightSemantic       = 1.25
	rrfWeightGraph          = 0.75
	rrfSubstringBonus       = 0.004
	minSemanticCosine       = 0.08
	minNeuralCosine         = 0.33
	embedWriteTimeout       = 15 * time.Second
	embedQueryTimeout       = 12 * time.Second
	privateVecRetryInterval = 5 * time.Second
)

// sealedVecMagic prefixes AES-256-GCM encrypted int8 vectors stored in fragment_embeddings
// for private/CLKA/Borg fragments (decrypted solely into RAM HNSW via chain.Port.DecryptAtRest).
var (
	sealedVecMagic   = [4]byte{'V', 'E', 1, 0}
	sealedVecMagicV2 = [4]byte{'V', 'E', 2, 0}
)

func isSealedVecBlob(b []byte) bool {
	if len(b) <= 4 {
		return false
	}
	return (b[0] == sealedVecMagic[0] && b[1] == sealedVecMagic[1] && b[2] == sealedVecMagic[2] && b[3] == sealedVecMagic[3]) ||
		(b[0] == sealedVecMagicV2[0] && b[1] == sealedVecMagicV2[1] && b[2] == sealedVecMagicV2[2] && b[3] == sealedVecMagicV2[3])
}

func isNeuralModelID(modelID string) bool {
	return modelID != "" && !strings.HasPrefix(modelID, "nektar-hash-")
}

func normVecDomain(class string) string {
	c := strings.ToLower(strings.TrimSpace(class))
	if c == "" {
		return "general"
	}
	return c
}

func (s *Service) sealVectorBlobForStorage(ctx context.Context, rec store.FragmentRecord, isPrivate bool, plainQuant []byte) ([]byte, error) {
	if !isPrivate {
		return plainQuant, nil
	}
	if s == nil || s.Chain() == nil {
		return nil, context.Canceled
	}
	dom := normVecDomain(rec.Class)
	if len(dom) > 255 {
		dom = dom[:255]
	}
	ep := rec.LatticeEpoch
	if rec.BorgGroup != "" && rec.BorgEpoch > 0 {
		ep = uint64(rec.BorgEpoch)
	}
	scope := fmt.Sprintf("nektar-vec-v2:%s:lvl=%d:dom=%s:ep=%d", rec.Shard, rec.Level, dom, ep)
	ct, err := s.Chain().EncryptAtRest(ctx, scope, plainQuant)
	if err != nil {
		return nil, err
	}
	hdrLen := 4 + 2 + 8 + 2 + len(dom)
	out := make([]byte, hdrLen+len(ct))
	copy(out[:4], sealedVecMagicV2[:])
	binary.BigEndian.PutUint16(out[4:6], uint16(max(rec.Level, 0)))
	binary.LittleEndian.PutUint64(out[6:14], ep)
	binary.BigEndian.PutUint16(out[14:16], uint16(len(dom)))
	copy(out[16:16+len(dom)], dom)
	copy(out[hdrLen:], ct)
	return out, nil
}

func (s *Service) openStoredVectorBlob(ctx context.Context, shard string, stored []byte) (plainQuant []byte, isPrivate bool, level int, ok bool) {
	if !isSealedVecBlob(stored) {
		return stored, false, 0, len(stored) > 0
	}
	if s == nil || s.Chain() == nil {
		return nil, true, 0, false
	}
	if stored[2] == sealedVecMagicV2[2] {
		if len(stored) < 16 {
			return nil, true, 0, false
		}
		lvl := int(binary.BigEndian.Uint16(stored[4:6]))
		ep := binary.LittleEndian.Uint64(stored[6:14])
		domLen := int(binary.BigEndian.Uint16(stored[14:16]))
		if len(stored) <= 16+domLen {
			return nil, true, lvl, false
		}
		dom := string(stored[16 : 16+domLen])
		scope := fmt.Sprintf("nektar-vec-v2:%s:lvl=%d:dom=%s:ep=%d", shard, lvl, dom, ep)
		pt, err := s.Chain().DecryptAtRest(ctx, scope, stored[16+domLen:])
		if err != nil || len(pt) == 0 {
			return nil, true, lvl, false
		}
		return pt, true, lvl, true
	}
	pt, err := s.Chain().DecryptAtRest(ctx, "nektar-vec-v1:"+shard, stored[4:])
	if err != nil || len(pt) == 0 {
		return nil, true, 0, false
	}
	return pt, true, 0, true
}

func fragVectorKey(shard string, seq int64) string {
	return shard + "\x00" + strconv.FormatInt(seq, 10)
}

func parseFragVectorKey(key string) (store.FragmentCoord, bool) {
	idx := strings.LastIndexByte(key, 0)
	if idx <= 0 || idx+1 >= len(key) {
		return store.FragmentCoord{}, false
	}
	seq, err := strconv.ParseInt(key[idx+1:], 10, 64)
	if err != nil || seq <= 0 {
		return store.FragmentCoord{}, false
	}
	return store.FragmentCoord{Shard: key[:idx], Seq: seq}, true
}

func composeEmbeddingText(path, class, text string) string {
	var b strings.Builder
	if p := strings.TrimSpace(path); p != "" {
		b.WriteString(p)
		b.WriteByte('\n')
	}
	if c := strings.TrimSpace(class); c != "" && !strings.EqualFold(c, "general") {
		b.WriteString(c)
		b.WriteByte('\n')
	}
	b.WriteString(text)
	return b.String()
}

// shardVectorIndex holds a lazily-hydrated per-topic (per-shard) RAM HNSW index alongside
// its private/level access-control metadata so single-topic queries never suffer cross-topic
// HNSW post-filter starvation and excluded shards (e.g. code-*) are never decrypted or scanned.
type shardVectorIndex struct {
	mu                sync.RWMutex
	idx               *vector.HNSW
	private           map[string]bool
	levels            map[string]int
	loaded            bool
	hasSkippedPrivate bool
	lastPrivateRetry  time.Time
}

func isSyntheticSnapshotClass(class string) bool {
	switch strings.ToLower(strings.TrimSpace(class)) {
	case "merge", "rm", "delete", "revert", "snapshot", "cherry-pick", "fork", "tombstone":
		return true
	default:
		return false
	}
}

// isIndexableForEmbeddings returns false for system shards, forgotten fragments,
// non-destructive retraction JSON markers, and synthetic Git tree-snapshot commit stubs.
func isIndexableForEmbeddings(rec store.FragmentRecord) bool {
	if rec.Forgotten || IsSystemShard(rec.Shard) {
		return false
	}
	cls := strings.ToLower(strings.TrimSpace(rec.Class))
	if cls == "retraction" {
		return false
	}
	if strings.TrimSpace(rec.Path) == "" && isSyntheticSnapshotClass(cls) {
		return false
	}
	return true
}

// SetHybridEmbedder attaches or replaces the pluggable semantic embedding provider (nil disables vector search).
func (s *Service) SetHybridEmbedder(emb vector.Embedder) {
	s.vecMu.Lock()
	s.hybridEmbedder = emb
	s.vecByShard = nil
	s.vecModelID = ""
	s.vecMu.Unlock()
	s.wakeEmbeddingBackfill()
}

// ResetVectorIndexCache forces per-topic RAM HNSW indexes to reload lazily from SQLite on the next query/write
// (e.g. after AdaptiveEmbedder hot-swaps models or after wallet unlock).
func (s *Service) ResetVectorIndexCache() {
	s.vecMu.Lock()
	s.vecByShard = nil
	s.vecModelID = ""
	s.vecMu.Unlock()
}

// HybridEmbedder returns the currently configured semantic embedder (nil when offline/unconfigured).
func (s *Service) HybridEmbedder() vector.Embedder {
	s.vecMu.RLock()
	defer s.vecMu.RUnlock()
	return s.hybridEmbedder
}

// HasNeuralEmbedder reports whether an active non-hash neural embedder (e.g. local bge-m3) is attached.
func (s *Service) HasNeuralEmbedder() bool {
	if s == nil {
		return false
	}
	_, modelID := s.activeEmbedderAndModel()
	return isNeuralModelID(modelID)
}

// PinEmbedderModel pins the required embedder model ID (§2 deterministic retrieval boundary);
// pass "" to clear the pin. Unpinned models are refused fail-closed during indexing and vector recall.
func (s *Service) PinEmbedderModel(modelID string) {
	s.vecMu.Lock()
	s.pinnedEmbedModel = strings.TrimSpace(modelID)
	s.vecMu.Unlock()
}

// PinnedEmbedderModel returns the pinned embedder model ID, or "" if unpinned.
func (s *Service) PinnedEmbedderModel() string {
	s.vecMu.RLock()
	defer s.vecMu.RUnlock()
	return s.pinnedEmbedModel
}

func (s *Service) activeEmbedderAndModel() (vector.Embedder, string) {
	s.vecMu.RLock()
	emb := s.hybridEmbedder
	pinned := s.pinnedEmbedModel
	s.vecMu.RUnlock()
	if emb == nil {
		return nil, ""
	}
	modelID := emb.ModelID()
	if modelID == "" || (pinned != "" && modelID != pinned) {
		return nil, ""
	}
	return emb, modelID
}

func (s *Service) getOrCreateShardVectorBucket(shard, modelID string) *shardVectorIndex {
	s.vecMu.RLock()
	if s.vecModelID == modelID && s.vecByShard != nil {
		if sv := s.vecByShard[shard]; sv != nil {
			s.vecMu.RUnlock()
			return sv
		}
	}
	s.vecMu.RUnlock()

	s.vecMu.Lock()
	defer s.vecMu.Unlock()
	if s.vecModelID != modelID || s.vecByShard == nil {
		s.vecByShard = make(map[string]*shardVectorIndex)
		s.vecModelID = modelID
	}
	sv := s.vecByShard[shard]
	if sv == nil {
		sv = &shardVectorIndex{}
		s.vecByShard[shard] = sv
	}
	return sv
}

func (s *Service) ensureShardVectorIndex(shard string) (*shardVectorIndex, vector.Embedder) {
	shard = strings.TrimSpace(shard)
	if shard == "" || IsSystemShard(shard) {
		return nil, nil
	}
	emb, modelID := s.activeEmbedderAndModel()
	if emb == nil || modelID == "" {
		return nil, nil
	}
	sv := s.getOrCreateShardVectorBucket(shard, modelID)

	sv.mu.RLock()
	if sv.loaded && sv.idx != nil && (!sv.hasSkippedPrivate || time.Since(sv.lastPrivateRetry) < privateVecRetryInterval) {
		sv.mu.RUnlock()
		return sv, emb
	}
	sv.mu.RUnlock()

	sv.mu.Lock()
	defer sv.mu.Unlock()
	retryPrivateOnly := sv.loaded && sv.idx != nil
	if retryPrivateOnly && (!sv.hasSkippedPrivate || time.Since(sv.lastPrivateRetry) < privateVecRetryInterval) {
		return sv, emb
	}
	if !retryPrivateOnly || sv.idx == nil {
		sv.idx = vector.NewHNSW()
		sv.private = make(map[string]bool)
		sv.levels = make(map[string]int)
	}
	skippedPrivate := s.hydrateShardVectorIndexLocked(sv, shard, modelID, retryPrivateOnly)
	sv.loaded = true
	sv.hasSkippedPrivate = skippedPrivate > 0
	if skippedPrivate > 0 {
		sv.lastPrivateRetry = time.Now()
	} else {
		sv.lastPrivateRetry = time.Time{}
	}
	return sv, emb
}

func (s *Service) hydrateShardVectorIndexLocked(sv *shardVectorIndex, shard, modelID string, retryPrivateOnly bool) int {
	if s.db == nil {
		return 0
	}
	rows, err := s.db.ListFragmentEmbeddings(modelID, shard)
	if err != nil || len(rows) == 0 {
		return 0
	}
	superseded := s.CollectSupersededSeqs(shard)
	bgCtx := context.Background()
	skippedPrivate := 0
	for _, row := range rows {
		if superseded[row.Seq] > 0 {
			continue
		}
		k := fragVectorKey(row.Shard, row.Seq)
		if retryPrivateOnly && (!isSealedVecBlob(row.VecBlob) || sv.private[k]) {
			continue
		}
		frag, fErr := s.db.GetFragment(row.Shard, row.Seq)
		if fErr == nil && !isIndexableForEmbeddings(frag) {
			continue
		}
		plainBlob, isPriv, lvl, ok := s.openStoredVectorBlob(bgCtx, row.Shard, row.VecBlob)
		if !ok {
			if isPriv {
				skippedPrivate++
			}
			continue
		}
		if lvl == 0 && fErr == nil && frag.Level > 0 {
			lvl = frag.Level
		}
		if err := sv.idx.UpsertBlob(k, plainBlob); err == nil {
			if isPriv {
				sv.private[k] = true
			}
			if lvl > 0 {
				sv.levels[k] = lvl
			}
		}
	}
	return skippedPrivate
}

func upsertShardVector(sv *shardVectorIndex, shard string, seq int64, plainBlob []byte, isPrivate bool, level int) {
	if sv == nil {
		return
	}
	k := fragVectorKey(shard, seq)
	sv.mu.Lock()
	if sv.idx == nil {
		sv.idx = vector.NewHNSW()
	}
	if err := sv.idx.UpsertBlob(k, plainBlob); err == nil {
		if isPrivate {
			if sv.private == nil {
				sv.private = make(map[string]bool)
			}
			sv.private[k] = true
		}
		if level > 0 {
			if sv.levels == nil {
				sv.levels = make(map[string]int)
			}
			sv.levels[k] = level
		}
	}
	sv.mu.Unlock()
}

// indexFragmentEmbeddingBestEffort computes, int8-quantizes, persists, and indexes an embedding.
// Public fragments store plain VQ blobs; private CLKA/Borg fragments are embedded ONLY when the
// active embedder permits private plaintext (local loopback by default) and are AES-256-GCM sealed
// at rest in SQLite via chain.Port.EncryptAtRest. Never fails Remember when the embedder is offline.
func (s *Service) indexFragmentEmbeddingBestEffort(ctx context.Context, rec store.FragmentRecord, plainText string) {
	if s == nil || s.db == nil || !isIndexableForEmbeddings(rec) {
		return
	}
	if strings.TrimSpace(plainText) == "" {
		return
	}
	sv, emb := s.ensureShardVectorIndex(rec.Shard)
	if emb == nil || sv == nil {
		return
	}
	isPrivate := rec.BorgGroup != "" || rec.LatticeEpoch > 0
	if isPrivate && !vector.EmbedderAllowsPrivate(emb) {
		return
	}
	eCtx, cancel := context.WithTimeout(ctx, embedWriteTimeout)
	defer cancel()
	vecs, err := vector.EmbedWithKind(eCtx, emb, vector.KindDocument, []string{composeEmbeddingText(rec.Path, rec.Class, plainText)})
	if err != nil || len(vecs) == 0 || len(vecs[0]) == 0 {
		return
	}
	plainBlob, err := vector.QuantizeInt8(vecs[0])
	if err != nil {
		return
	}
	storeBlob, err := s.sealVectorBlobForStorage(ctx, rec, isPrivate, plainBlob)
	if err != nil {
		return
	}
	if err := s.db.SaveFragmentEmbedding(store.FragmentEmbeddingRow{
		Shard:     rec.Shard,
		Seq:       rec.Seq,
		ModelID:   emb.ModelID(),
		Dims:      len(vecs[0]),
		VecBlob:   storeBlob,
		UpdatedAt: time.Now().Unix(),
	}); err != nil {
		return
	}
	upsertShardVector(sv, rec.Shard, rec.Seq, plainBlob, isPrivate, rec.Level)
}

type batchEmbedTarget struct {
	rec       store.FragmentRecord
	plainText string
}

const batchEmbedChunkSize = 64

// indexFragmentEmbeddingsBatchBestEffort embeds a batch of newly committed fragments in one
// provider round-trip per chunk (up to 64 texts per EmbedWithKind call) instead of N sequential
// single-text HTTP calls during RememberBatch / bulk vault ingestion.
func (s *Service) indexFragmentEmbeddingsBatchBestEffort(ctx context.Context, shard string, items []batchEmbedTarget) {
	if s == nil || s.db == nil || len(items) == 0 {
		return
	}
	sv, emb := s.ensureShardVectorIndex(shard)
	if emb == nil || sv == nil {
		return
	}
	allowPriv := vector.EmbedderAllowsPrivate(emb)
	eligible := make([]batchEmbedTarget, 0, len(items))
	for _, it := range items {
		if !isIndexableForEmbeddings(it.rec) || strings.TrimSpace(it.plainText) == "" {
			continue
		}
		isPrivate := it.rec.BorgGroup != "" || it.rec.LatticeEpoch > 0
		if isPrivate && !allowPriv {
			continue
		}
		eligible = append(eligible, it)
	}
	for start := 0; start < len(eligible); start += batchEmbedChunkSize {
		end := min(start+batchEmbedChunkSize, len(eligible))
		chunk := eligible[start:end]
		texts := make([]string, len(chunk))
		for i, it := range chunk {
			texts[i] = composeEmbeddingText(it.rec.Path, it.rec.Class, it.plainText)
		}
		eCtx, cancel := context.WithTimeout(ctx, max(embedWriteTimeout*4, 30*time.Second))
		vecs, err := vector.EmbedWithKind(eCtx, emb, vector.KindDocument, texts)
		cancel()
		if err != nil || len(vecs) != len(chunk) {
			return
		}
		nowUnix := time.Now().Unix()
		for i, it := range chunk {
			if len(vecs[i]) == 0 {
				continue
			}
			plainBlob, qErr := vector.QuantizeInt8(vecs[i])
			if qErr != nil {
				continue
			}
			isPrivate := it.rec.BorgGroup != "" || it.rec.LatticeEpoch > 0
			storeBlob, sErr := s.sealVectorBlobForStorage(ctx, it.rec, isPrivate, plainBlob)
			if sErr != nil {
				continue
			}
			if err := s.db.SaveFragmentEmbedding(store.FragmentEmbeddingRow{
				Shard:     it.rec.Shard,
				Seq:       it.rec.Seq,
				ModelID:   emb.ModelID(),
				Dims:      len(vecs[i]),
				VecBlob:   storeBlob,
				UpdatedAt: nowUnix,
			}); err != nil {
				continue
			}
			upsertShardVector(sv, it.rec.Shard, it.rec.Seq, plainBlob, isPrivate, it.rec.Level)
		}
	}
}

func (s *Service) evictFragmentVector(shard string, seq int64) {
	if s == nil || shard == "" || seq <= 0 {
		return
	}
	s.vecMu.RLock()
	var sv *shardVectorIndex
	if s.vecByShard != nil {
		sv = s.vecByShard[shard]
	}
	s.vecMu.RUnlock()
	if sv == nil {
		return
	}
	k := fragVectorKey(shard, seq)
	sv.mu.Lock()
	idx := sv.idx
	if sv.private != nil {
		delete(sv.private, k)
	}
	if sv.levels != nil {
		delete(sv.levels, k)
	}
	sv.mu.Unlock()
	if idx != nil {
		idx.Delete(k)
	}
}

const (
	queryVecCacheMaxEntries = 128
	queryVecCacheTTL        = 10 * time.Minute
)

type cachedQueryVec struct {
	vec       []float32
	expiresAt time.Time
}

func (s *Service) embedQueryCached(ctx context.Context, emb vector.Embedder, query string) []float32 {
	q := strings.TrimSpace(query)
	if emb == nil || q == "" {
		return nil
	}
	key := emb.ModelID() + "\x00" + q
	now := time.Now()
	s.queryVecMu.Lock()
	if s.queryVecCache != nil {
		if ent, ok := s.queryVecCache[key]; ok && now.Before(ent.expiresAt) {
			s.queryVecMu.Unlock()
			return ent.vec
		}
	}
	s.queryVecMu.Unlock()

	vAny, _, _ := s.queryVecSF.Do(key, func() (any, error) {
		eCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), embedQueryTimeout)
		defer cancel()
		vecs, err := vector.EmbedWithKind(eCtx, emb, vector.KindQuery, []string{q})
		if err != nil || len(vecs) == 0 || len(vecs[0]) == 0 {
			return nil, nil
		}
		vec := vecs[0]
		ts := time.Now()
		s.queryVecMu.Lock()
		if s.queryVecCache == nil {
			s.queryVecCache = make(map[string]cachedQueryVec, 32)
		}
		if len(s.queryVecCache) >= queryVecCacheMaxEntries {
			for k, v := range s.queryVecCache {
				if ts.After(v.expiresAt) {
					delete(s.queryVecCache, k)
				}
			}
			if len(s.queryVecCache) >= queryVecCacheMaxEntries {
				s.queryVecCache = make(map[string]cachedQueryVec, 32)
			}
		}
		s.queryVecCache[key] = cachedQueryVec{vec: vec, expiresAt: ts.Add(queryVecCacheTTL)}
		s.queryVecMu.Unlock()
		return vec, nil
	})
	vec, _ := vAny.([]float32)
	return vec
}

type vecSearchOpts struct {
	shard         string
	allowedShards map[string]bool
	query         string
	limit         int
	allowPrivate  bool
	maxLevel      int
}

func searchShardVectorIndex(sv *shardVectorIndex, queryVec []float32, limit int, allowPrivate bool, maxLevel int, minCos float32) []vector.Hit {
	if sv == nil || limit <= 0 {
		return nil
	}
	sv.mu.RLock()
	idx := sv.idx
	if idx == nil || idx.Len() == 0 {
		sv.mu.RUnlock()
		return nil
	}
	var privSnapshot map[string]bool
	if !allowPrivate && len(sv.private) > 0 {
		privSnapshot = make(map[string]bool, len(sv.private))
		for k, v := range sv.private {
			privSnapshot[k] = v
		}
	}
	var lvlSnapshot map[string]int
	if maxLevel >= 0 && len(sv.levels) > 0 {
		lvlSnapshot = make(map[string]int, len(sv.levels))
		for k, v := range sv.levels {
			lvlSnapshot[k] = v
		}
	}
	sv.mu.RUnlock()

	var allowFn func(string) bool
	if len(privSnapshot) > 0 || len(lvlSnapshot) > 0 {
		allowFn = func(k string) bool {
			if len(privSnapshot) > 0 && privSnapshot[k] {
				return false
			}
			if len(lvlSnapshot) > 0 && lvlSnapshot[k] > maxLevel {
				return false
			}
			return true
		}
	}
	raw := idx.Search(queryVec, limit, allowFn)
	if len(raw) == 0 {
		return nil
	}
	out := make([]vector.Hit, 0, len(raw))
	for _, h := range raw {
		if h.Score >= minCos {
			out = append(out, h)
		}
	}
	return out
}

func (s *Service) resolveVectorSearchTargets(opts vecSearchOpts) ([]*shardVectorIndex, vector.Embedder) {
	if opts.shard != "" {
		sv, emb := s.ensureShardVectorIndex(opts.shard)
		if sv == nil || emb == nil {
			return nil, nil
		}
		sv.mu.RLock()
		n := 0
		if sv.idx != nil {
			n = sv.idx.Len()
		}
		sv.mu.RUnlock()
		if n == 0 {
			return nil, nil
		}
		return []*shardVectorIndex{sv}, emb
	}
	var shards []string
	if len(opts.allowedShards) > 0 {
		shards = make([]string, 0, len(opts.allowedShards))
		for sh := range opts.allowedShards {
			if !IsSystemShard(sh) {
				shards = append(shards, sh)
			}
		}
		sort.Strings(shards)
	} else if all, err := s.ListUserShards(); err == nil {
		for _, sh := range all {
			if !strings.HasPrefix(strings.ToLower(sh), "code-") {
				shards = append(shards, sh)
			}
		}
	}
	if len(shards) == 0 {
		return nil, nil
	}
	var (
		emb     vector.Embedder
		targets []*shardVectorIndex
	)
	for _, sh := range shards {
		sv, e := s.ensureShardVectorIndex(sh)
		if e == nil || sv == nil {
			continue
		}
		emb = e
		sv.mu.RLock()
		n := 0
		if sv.idx != nil {
			n = sv.idx.Len()
		}
		sv.mu.RUnlock()
		if n > 0 {
			targets = append(targets, sv)
		}
	}
	if len(targets) == 0 || emb == nil {
		return nil, nil
	}
	return targets, emb
}

func (s *Service) searchVectorCandidates(ctx context.Context, opts vecSearchOpts) (map[store.FragmentCoord]int, map[store.FragmentCoord]float64) {
	if strings.TrimSpace(opts.query) == "" || opts.limit <= 0 {
		return nil, nil
	}
	targets, emb := s.resolveVectorSearchTargets(opts)
	if len(targets) == 0 || emb == nil {
		return nil, nil
	}
	queryVec := s.embedQueryCached(ctx, emb, opts.query)
	if len(queryVec) == 0 {
		return nil, nil
	}
	minCos := float32(minSemanticCosine)
	if isNeuralModelID(emb.ModelID()) {
		minCos = float32(minNeuralCosine)
	}
	var hits []vector.Hit
	for _, sv := range targets {
		shHits := searchShardVectorIndex(sv, queryVec, opts.limit, opts.allowPrivate, opts.maxLevel, minCos)
		if len(shHits) > 0 {
			hits = append(hits, shHits...)
		}
	}
	if len(hits) == 0 {
		return nil, nil
	}
	if len(targets) > 1 {
		sort.SliceStable(hits, func(i, j int) bool {
			if hits[i].Score != hits[j].Score {
				return hits[i].Score > hits[j].Score
			}
			return hits[i].Key < hits[j].Key
		})
		if len(hits) > opts.limit {
			hits = hits[:opts.limit]
		}
	}
	ranks := make(map[store.FragmentCoord]int, len(hits))
	sims := make(map[store.FragmentCoord]float64, len(hits))
	rank := 0
	for _, h := range hits {
		coord, ok := parseFragVectorKey(h.Key)
		if !ok {
			continue
		}
		ranks[coord] = rank
		sims[coord] = float64(h.Score)
		rank++
	}
	return ranks, sims
}

func (s *Service) searchGraphCandidates(
	shard string,
	allowedShards map[string]bool,
	query string,
	seedCoords []store.FragmentCoord,
	limit int,
	maxLevel int,
) map[store.FragmentCoord]int {
	if s == nil || s.db == nil {
		return nil
	}
	seeds := ExtractQueryEntities(query)
	if len(seedCoords) > 0 {
		if extra, err := s.db.EntitiesForFragments(seedCoords, 16); err == nil && len(extra) > 0 {
			seeds = append(seeds, extra...)
		}
	}
	if len(seeds) == 0 {
		return nil
	}
	ghits, err := s.db.TraverseMemoryEdgesWithMaxLevel(shard, seeds, 2, limit, maxLevel)
	if err != nil || len(ghits) == 0 {
		return nil
	}
	ranks := make(map[store.FragmentCoord]int, len(ghits))
	rank := 0
	for _, gh := range ghits {
		if shard == "" && len(allowedShards) > 0 && !allowedShards[gh.Shard] {
			continue
		}
		ranks[store.FragmentCoord{Shard: gh.Shard, Seq: gh.Seq}] = rank
		rank++
	}
	return ranks
}

type rrfFusionInput struct {
	coords                []store.FragmentCoord
	lexRanks              map[store.FragmentCoord]int
	bm25Scores            map[store.FragmentCoord]float64
	vecRanks              map[store.FragmentCoord]int
	graphRanks            map[store.FragmentCoord]int
	subHits               map[store.FragmentCoord]bool
	external              map[store.FragmentCoord]bool
	applyExternalDiscount bool
}

type rrfFusedScore struct {
	Coord     store.FragmentCoord
	Score     float64
	MatchMode string
}

// fuseHybridRRF combines Lexical (BM25/FTS5), Semantic (HNSW cosine), and Graph (1/2-hop proximity)
// rankings via Reciprocal Rank Fusion (k=60), applying an optional -15% external OriginTier discount.
func fuseHybridRRF(in rrfFusionInput) []rrfFusedScore {
	var maxBM25, sumBM25 float64
	var nonZeroBM25 int
	for _, sc := range in.bm25Scores {
		if sc > 0 {
			nonZeroBM25++
			sumBM25 += sc
			if sc > maxBM25 {
				maxBM25 = sc
			}
		}
	}
	var meanBM25 float64
	if nonZeroBM25 >= 2 {
		meanBM25 = sumBM25 / float64(nonZeroBM25)
	}

	out := make([]rrfFusedScore, 0, len(in.coords))
	seen := make(map[store.FragmentCoord]struct{}, len(in.coords))
	for _, c := range in.coords {
		if _, dup := seen[c]; dup {
			continue
		}
		seen[c] = struct{}{}

		var score float64
		var signals int
		lexRank, hasLex := in.lexRanks[c]
		vecRank, hasVec := in.vecRanks[c]
		graphRank, hasGraph := in.graphRanks[c]

		if hasLex {
			score += rrfWeightLexical / (rrfConstantK + float64(lexRank+1))
			if maxBM25 > 0 && meanBM25 > 0 {
				if bScore := in.bm25Scores[c]; bScore > meanBM25*1.5 {
					score += 0.025 * (bScore / maxBM25)
				}
			}
			signals++
		}
		if hasVec {
			score += rrfWeightSemantic / (rrfConstantK + float64(vecRank+1))
			signals++
		}
		if hasGraph {
			score += rrfWeightGraph / (rrfConstantK + float64(graphRank+1))
			signals++
		}
		if in.subHits[c] {
			score += rrfSubstringBonus
			if !hasLex {
				hasLex = true
				signals++
			}
		}
		if score <= 0 {
			continue
		}
		if in.applyExternalDiscount && in.external[c] {
			score *= 0.85
		}
		mode := "keyword"
		switch {
		case signals >= 2:
			mode = "hybrid"
		case hasVec && !hasLex && !hasGraph:
			mode = "semantic"
		case hasGraph && !hasLex && !hasVec:
			mode = "graph"
		}
		out = append(out, rrfFusedScore{
			Coord:     c,
			Score:     score,
			MatchMode: mode,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if math.Abs(out[i].Score-out[j].Score) > 1e-12 {
			return out[i].Score > out[j].Score
		}
		if out[i].Coord.Shard != out[j].Coord.Shard {
			return out[i].Coord.Shard < out[j].Coord.Shard
		}
		return out[i].Coord.Seq > out[j].Coord.Seq
	})
	return out
}

func buildLexicalRankMap(
	coords []store.FragmentCoord,
	bm25Scores []float64,
	ftsRank map[store.FragmentCoord]int,
) map[store.FragmentCoord]int {
	type lexItem struct {
		coord store.FragmentCoord
		score float64
	}
	var items []lexItem
	for i, c := range coords {
		sc := bm25Scores[i]
		if r, ok := ftsRank[c]; ok {
			sc += 1.0 / (rrfConstantK + float64(r+1))
		}
		if sc > 0 {
			items = append(items, lexItem{coord: c, score: sc})
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		if math.Abs(items[i].score-items[j].score) > 1e-12 {
			return items[i].score > items[j].score
		}
		if items[i].coord.Shard != items[j].coord.Shard {
			return items[i].coord.Shard < items[j].coord.Shard
		}
		return items[i].coord.Seq > items[j].coord.Seq
	})
	ranks := make(map[store.FragmentCoord]int, len(items))
	for idx, it := range items {
		ranks[it.coord] = idx
	}
	return ranks
}
