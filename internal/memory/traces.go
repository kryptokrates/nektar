package memory

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/klauspost/compress/zstd"

	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/lattice"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/store"
)

const (
	// MaxTracePayloadRawBytes bounds a single trace side-payload before Zstd compression (4 MiB).
	MaxTracePayloadRawBytes = 4 << 20
	// MaxTraceDecompressedBytes caps Zstd decompression to prevent decompression-bomb DoS (16 MiB).
	MaxTraceDecompressedBytes = 16 << 20
)

var (
	traceZstdEncOnce sync.Once
	traceZstdEnc     *zstd.Encoder
	traceZstdDecOnce sync.Once
	traceZstdDec     *zstd.Decoder
)

func getTraceZstdEncoder() (*zstd.Encoder, error) {
	var initErr error
	traceZstdEncOnce.Do(func() {
		traceZstdEnc, initErr = zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedDefault))
	})
	if traceZstdEnc == nil {
		return zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedDefault))
	}
	return traceZstdEnc, initErr
}

func getTraceZstdDecoder() (*zstd.Decoder, error) {
	var initErr error
	traceZstdDecOnce.Do(func() {
		traceZstdDec, initErr = zstd.NewReader(nil, zstd.WithDecoderMaxMemory(MaxTraceDecompressedBytes))
	})
	if traceZstdDec == nil {
		return zstd.NewReader(nil, zstd.WithDecoderMaxMemory(MaxTraceDecompressedBytes))
	}
	return traceZstdDec, initErr
}

// AppendTraceInput describes one execution transition (SessionStart, PromptPrefetch, PostToolUse,
// PreCompact, GroundedAnswer, WrapExec) to commit into a Space's Dual-Class Merkle Automaton.
type AppendTraceInput struct {
	Space          string              `json:"space"`
	SessionID      string              `json:"sessionId"`
	Client         string              `json:"client"`
	EventKind      core.TraceEventKind `json:"eventKind"`
	ToolName       string              `json:"toolName,omitempty"`
	InputBytes     []byte              `json:"inputBytes,omitempty"`
	InputDigest    string              `json:"inputDigest,omitempty"`
	OutputBytes    []byte              `json:"outputBytes,omitempty"`
	OutputDigest   string              `json:"outputDigest,omitempty"`
	PayloadBytes   []byte              `json:"payloadBytes,omitempty"`
	DerivedFromIDs []string            `json:"derivedFromIds,omitempty"`
	Summary        string              `json:"summary,omitempty"`
	Level          int                 `json:"level,omitempty"`
	HasSecret      bool                `json:"hasSecret,omitempty"`
	Public         bool                `json:"public,omitempty"`
	TimestampMS    int64               `json:"timestampMs,omitempty"`
}

// AppendTraceResult summarizes a persisted, CLKA-encrypted, 0x02-anchored ClassTrace transition.
type AppendTraceResult struct {
	Space          string `json:"space"`
	Seq            int64  `json:"seq"`
	TraceID        string `json:"traceId"`
	SessionID      string `json:"sessionId"`
	SessionSeq     uint64 `json:"sessionSeq"`
	PrevTraceHash  string `json:"prevTraceHash"`
	TransitionHash string `json:"transitionHash"`
	Leaf           string `json:"leaf"`
	Level          int    `json:"level"`
	Encrypted      bool   `json:"encrypted"`
	PayloadStored  bool   `json:"payloadStored"`
	Dedup          bool   `json:"dedup,omitempty"`
}

// TraceView renders a decrypted ClassTrace transition plus optional decompressed payload for CLI/UI inspection.
type TraceView struct {
	Seq           int64                    `json:"seq"`
	Leaf          string                   `json:"leaf"`
	Level         int                      `json:"level"`
	AnchorTxID    string                   `json:"anchorTxid,omitempty"`
	Transition    core.CanonicalTransition `json:"transition"`
	Payload       string                   `json:"payload,omitempty"`
	PayloadPruned bool                     `json:"payloadPruned,omitempty"`
}

func resolveDigestOrSHA256(explicitHex string, raw []byte) (string, error) {
	if s := strings.ToLower(strings.TrimSpace(explicitHex)); s != "" {
		b, err := hex.DecodeString(s)
		if err != nil || len(b) != 32 {
			return "", errors.New("memory: trace digest must be 64-char hex")
		}
		return s, nil
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func scrubTraceSummary(raw string) (clean string, sawSecret bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	sr := policy.Scrub(trimmed)
	if sr.Verdict == policy.ScrubBlocked || len(sr.BlockedRules) > 0 {
		sawSecret = true
		trimmed = "[REDACTED-SECRET]"
	} else if sr.SanitizedText != "" {
		trimmed = sr.SanitizedText
	}
	if len(trimmed) > core.MaxTraceSummaryBytes {
		trimmed = trimmed[:core.MaxTraceSummaryBytes]
		for len(trimmed) > 0 && !utf8.ValidString(trimmed) {
			trimmed = trimmed[:len(trimmed)-1]
		}
	}
	return trimmed, sawSecret
}

// AppendTrace atomically serializes, signs, CLKA-seals (with disjoint "trace:<event>" HKDF context),
// and persists a 0x02-domain-separated ClassTrace transition inside the Space's SQLite `BEGIN IMMEDIATE`
// session queue so parallel PostToolUse hook bursts never fork PrevTraceHash.
func (s *Service) AppendTrace(ctx context.Context, in AppendTraceInput) (*AppendTraceResult, error) {
	if s == nil || s.db == nil || s.port == nil {
		return nil, errors.New("memory: service unavailable")
	}
	space := strings.TrimSpace(in.Space)
	if space == "" {
		space = PersonalSpace
	}
	if err := ValidateShardName(space, false); err != nil {
		return nil, err
	}
	sessionID := strings.TrimSpace(in.SessionID)
	if sessionID == "" {
		return nil, errors.New("memory: trace sessionId is required")
	}
	clientID := strings.TrimSpace(in.Client)
	if clientID == "" {
		clientID = "nektar"
	}
	if !core.ValidTraceEventKind(in.EventKind) {
		return nil, fmt.Errorf("memory: invalid trace eventKind %q", in.EventKind)
	}
	if len(in.PayloadBytes) > MaxTracePayloadRawBytes {
		return nil, fmt.Errorf("memory: trace payload (%d bytes) exceeds %d byte limit", len(in.PayloadBytes), MaxTracePayloadRawBytes)
	}

	inDigest, err := resolveDigestOrSHA256(in.InputDigest, in.InputBytes)
	if err != nil {
		return nil, err
	}
	outDigest, err := resolveDigestOrSHA256(in.OutputDigest, in.OutputBytes)
	if err != nil {
		return nil, err
	}

	cleanSummary, summaryHadSecret := scrubTraceSummary(in.Summary)
	hasSecret := in.HasSecret || summaryHadSecret
	payloadBytes := in.PayloadBytes
	var payloadDigest string
	if len(payloadBytes) > 0 {
		if utf8.Valid(payloadBytes) {
			sr := policy.Scrub(string(payloadBytes))
			if sr.Verdict == policy.ScrubBlocked || len(sr.BlockedRules) > 0 {
				hasSecret = true
			}
			if sr.SanitizedText != "" && sr.Verdict == policy.ScrubRedacted {
				payloadBytes = []byte(sr.SanitizedText)
			}
		}
		pSum := sha256.Sum256(payloadBytes)
		payloadDigest = hex.EncodeToString(pSum[:])
	}

	effLevel := ResolveUserNoteLevel(in.Level, in.Public, "", hasSecret)
	if hasSecret {
		in.Public = false
	}
	useCLKA := !in.Public && s.lattice != nil
	tsMS := in.TimestampMS
	if tsMS <= 0 {
		tsMS = time.Now().UnixMilli()
	}
	nowUnix := tsMS / 1000
	if nowUnix <= 0 {
		nowUnix = time.Now().Unix()
	}

	traceUUID, err := core.NewTraceUUIDv7()
	if err != nil {
		return nil, err
	}
	signerPub := strings.ToLower(strings.TrimSpace(s.port.IdentityPubHex()))

	var builtSessionSeq uint64
	var builtTransHash string
	var payloadStored bool

	stored, dedup, err := s.db.AppendTraceTransitionAtomic(ctx, space, sessionID, func(prevTraceHash string, nextSessionSeq uint64) (store.FragmentRecord, *store.TracePayloadRow, error) {
		ct := core.CanonicalTransition{
			Version:        1,
			Class:          core.RecordClassTrace,
			ID:             traceUUID,
			Space:          space,
			SessionID:      sessionID,
			SessionSeq:     nextSessionSeq,
			Client:         clientID,
			EventKind:      in.EventKind,
			ToolName:       strings.TrimSpace(in.ToolName),
			PrevTraceHash:  prevTraceHash,
			InputDigest:    inDigest,
			OutputDigest:   outDigest,
			PayloadDigest:  payloadDigest,
			DerivedFromIDs: append([]string(nil), in.DerivedFromIDs...),
			Summary:        cleanSummary,
			TimestampMS:    tsMS,
			SignerPub:      signerPub,
		}
		sigDigest, dErr := core.UnsignedCanonicalTransitionDigest(ct)
		if dErr != nil {
			return store.FragmentRecord{}, nil, dErr
		}
		sigDER, sErr := s.port.SignDigest(ctx, sigDigest)
		if sErr != nil {
			return store.FragmentRecord{}, nil, fmt.Errorf("memory: sign CanonicalTransition: %w", sErr)
		}
		ct.SignatureHex = hex.EncodeToString(sigDER)

		canonCBOR, transHashBytes, hErr := core.ComputeCanonicalTransitionHash(ct)
		if hErr != nil {
			return store.FragmentRecord{}, nil, hErr
		}
		transHashHex := core.ToHex(transHashBytes)

		prov := core.Provenance{
			Source:    clientID,
			Time:      nowUnix,
			ModelID:   "nektar-trace/v1",
			SignerPub: signerPub,
		}
		provSig, pErr := s.port.SignDigest(ctx, core.ProvenanceDigest(canonCBOR, prov))
		if pErr != nil {
			return store.FragmentRecord{}, nil, fmt.Errorf("memory: sign trace provenance: %w", pErr)
		}
		prov.Signature = provSig
		provBytes := core.SerializeProvenance(prov)
		hdpBytes := core.ComputeHDPV2(canonCBOR, prov)
		hdpHex := core.ToHex(hdpBytes)

		rec := store.FragmentRecord{
			Shard:          space,
			HDP:            hdpHex,
			Provenance:     provBytes,
			Level:          effLevel,
			Class:          "trace",
			Public:         in.Public,
			CreatedAt:      nowUnix,
			TransitionHash: transHashHex,
			RecordClass:    core.RecordClassTrace,
			SessionID:      sessionID,
			TraceID:        traceUUID,
			PrevTraceHash:  prevTraceHash,
			DerivedFromIDs: append([]string(nil), in.DerivedFromIDs...),
		}

		if useCLKA {
			var contentID [32]byte
			copy(contentID[:], hdpBytes)
			// Disjoint CLKA v3 HKDF subkey: ContextTag "trace:<event>" is cryptographically isolated from Notes ("fragment:<class>").
			sctx := s.buildLatticeSealContext(space, "trace:"+string(in.EventKind), nowUnix)
			env, ck, lErr := s.lattice.SealFragmentWithContext(ctx, space, effLevel, "trace", sctx, contentID, canonCBOR)
			core.Zero32Array(&ck)
			if lErr != nil {
				return store.FragmentRecord{}, nil, fmt.Errorf("memory: lattice seal trace: %w", lErr)
			}
			metaBytes, mErr := json.Marshal(env)
			if mErr != nil {
				return store.FragmentRecord{}, nil, mErr
			}
			ctBytes, cErr := hex.DecodeString(env.Ciphertext)
			if cErr != nil {
				return store.FragmentRecord{}, nil, cErr
			}
			rec.Ciphertext = ctBytes
			rec.KeyedMeta = metaBytes
			rec.LatticeEpoch = env.Epoch
			rec.ContentSHA256 = s.computePrivateContentDigest(ctx, space, env.Epoch, effLevel, canonCBOR)
		} else {
			rec.Data = canonCBOR
			sum := sha256.Sum256(canonCBOR)
			rec.ContentSHA256 = hex.EncodeToString(sum[:])
		}

		rec.Leaf = core.ToHex(core.ComputeTraceLeafEnvelope(hdpBytes, core.ComputeEH(rec.Ciphertext), transHashBytes))

		var pRow *store.TracePayloadRow
		if len(payloadBytes) > 0 {
			enc, zErr := getTraceZstdEncoder()
			if zErr != nil {
				return store.FragmentRecord{}, nil, fmt.Errorf("memory: zstd init: %w", zErr)
			}
			zstdBytes := enc.EncodeAll(payloadBytes, make([]byte, 0, len(payloadBytes)/2+64))
			pRow = &store.TracePayloadRow{
				Shard:       space,
				RawBytes:    int64(len(payloadBytes)),
				PayloadSHA:  payloadDigest,
				CreatedUnix: nowUnix,
			}
			if useCLKA {
				var pID [32]byte
				pHashBytes, _ := hex.DecodeString(payloadDigest)
				copy(pID[:], pHashBytes)
				pCtx := s.buildLatticeSealContext(space, "trace_payload:"+string(in.EventKind), nowUnix)
				pEnv, pCK, plErr := s.lattice.SealFragmentWithContext(ctx, space, effLevel, "trace", pCtx, pID, zstdBytes)
				core.Zero32Array(&pCK)
				if plErr != nil {
					return store.FragmentRecord{}, nil, fmt.Errorf("memory: lattice seal trace payload: %w", plErr)
				}
				pMeta, pmErr := json.Marshal(pEnv)
				if pmErr != nil {
					return store.FragmentRecord{}, nil, pmErr
				}
				pRow.KeyedMeta = pMeta
			} else {
				pRow.PayloadZstd = zstdBytes
			}
			payloadStored = true
		}

		builtSessionSeq = nextSessionSeq
		builtTransHash = transHashHex
		return rec, pRow, nil
	})
	if err != nil {
		return nil, err
	}

	if !dedup {
		if bus := s.EventBus(); bus != nil && !IsSystemShard(space) {
			bus.Publish("shard:"+space, "fragment_committed", map[string]any{
				"shard": space,
				"seq":   stored.Seq,
				"class": "trace",
			})
		}
	}
	return &AppendTraceResult{
		Space:          space,
		Seq:            stored.Seq,
		TraceID:        stored.TraceID,
		SessionID:      stored.SessionID,
		SessionSeq:     builtSessionSeq,
		PrevTraceHash:  stored.PrevTraceHash,
		TransitionHash: builtTransHash,
		Leaf:           stored.Leaf,
		Level:          stored.Level,
		Encrypted:      stored.LatticeEpoch > 0,
		PayloadStored:  payloadStored,
		Dedup:          dedup,
	}, nil
}

func decodeTraceForPack(raw []byte) (core.CanonicalTransition, error) {
	ct, err := core.DecodeCanonicalTransitionCBOR(raw)
	if err != nil {
		return core.CanonicalTransition{}, err
	}
	if err := core.VerifyCanonicalTransition(ct); err != nil {
		return core.CanonicalTransition{}, err
	}
	return ct, nil
}

// OpenTraceTransition decrypts (if CLKA-sealed) and verifies a stored ClassTrace FragmentRecord.
func (s *Service) OpenTraceTransition(ctx context.Context, r store.FragmentRecord, principal policy.Principal) (core.CanonicalTransition, error) {
	if core.NormalizeRecordClass(r.RecordClass) != core.RecordClassTrace {
		return core.CanonicalTransition{}, fmt.Errorf("memory: %s#%d is not a trace fragment", r.Shard, r.Seq)
	}
	if principal.ID == "" {
		principal = ownerPrincipal()
	}
	if int(principal.Level) < r.Level {
		return core.CanonicalTransition{}, fmt.Errorf("memory: principal clearance L%d cannot open L%d trace %s#%d", principal.Level, r.Level, r.Shard, r.Seq)
	}
	raw := r.Data
	if len(raw) == 0 && r.LatticeEpoch > 0 {
		opened, ok := s.openFragmentPlaintext(ctx, r, openPlaintextOpts{
			principal:    principal,
			callerPub:    s.port.IdentityPubHex(),
			disallowBorg: true,
		})
		if !ok {
			return core.CanonicalTransition{}, fmt.Errorf("memory: failed to unseal trace %s#%d", r.Shard, r.Seq)
		}
		raw = opened
	}
	ct, err := core.DecodeCanonicalTransitionCBOR(raw)
	if err != nil {
		return core.CanonicalTransition{}, err
	}
	if err := core.VerifyCanonicalTransition(ct); err != nil {
		return core.CanonicalTransition{}, err
	}
	return ct, nil
}

// OpenTracePayload decrypts and Zstd-decompresses the optional side-payload for (shard, seq),
// verifying SHA-256 against PayloadSHA and enforcing MaxTraceDecompressedBytes.
func (s *Service) OpenTracePayload(ctx context.Context, shard string, seq int64, level int, principal policy.Principal) ([]byte, bool, error) {
	if s == nil || s.db == nil {
		return nil, false, errors.New("memory: service unavailable")
	}
	if principal.ID == "" {
		principal = ownerPrincipal()
	}
	if int(principal.Level) < level {
		return nil, false, fmt.Errorf("memory: principal clearance L%d cannot open L%d trace payload", principal.Level, level)
	}
	row, ok, err := s.db.GetTracePayload(shard, seq)
	if err != nil || !ok {
		return nil, false, err
	}
	zstdBytes := row.PayloadZstd
	if len(zstdBytes) == 0 && len(row.KeyedMeta) > 0 {
		var env lattice.SealedEnvelope
		if jErr := json.Unmarshal(row.KeyedMeta, &env); jErr != nil {
			return nil, false, jErr
		}
		opened, oErr := s.openLatticeEnvelope(ctx, &env, openPlaintextOpts{
			principal:    principal,
			disallowBorg: true,
		})
		if oErr != nil {
			return nil, false, oErr
		}
		zstdBytes = opened
	}
	dec, dErr := getTraceZstdDecoder()
	if dErr != nil {
		return nil, false, dErr
	}
	zr, rErr := zstd.NewReader(bytes.NewReader(zstdBytes), zstd.WithDecoderMaxMemory(MaxTraceDecompressedBytes))
	var raw []byte
	if rErr == nil {
		defer zr.Close()
		raw, rErr = io.ReadAll(io.LimitReader(zr, MaxTraceDecompressedBytes+1))
	} else {
		raw, rErr = dec.DecodeAll(zstdBytes, nil)
	}
	if rErr != nil {
		return nil, false, fmt.Errorf("memory: decompress trace payload: %w", rErr)
	}
	if len(raw) > MaxTraceDecompressedBytes {
		return nil, false, errors.New("memory: trace payload exceeds decompression safety cap")
	}
	if row.PayloadSHA != "" {
		sum := sha256.Sum256(raw)
		if !strings.EqualFold(hex.EncodeToString(sum[:]), row.PayloadSHA) {
			return nil, false, errors.New("memory: trace payload SHA-256 tamper detected")
		}
	}
	return raw, true, nil
}

func (s *Service) hydrateTraceViews(ctx context.Context, recs []store.FragmentRecord, includePayloads bool, principal policy.Principal) ([]TraceView, error) {
	if principal.ID == "" {
		principal = ownerPrincipal()
	}
	out := make([]TraceView, 0, len(recs))
	for _, r := range recs {
		if int(principal.Level) < r.Level {
			continue
		}
		ct, err := s.OpenTraceTransition(ctx, r, principal)
		if err != nil {
			return nil, err
		}
		tv := TraceView{
			Seq:        r.Seq,
			Leaf:       r.Leaf,
			Level:      r.Level,
			AnchorTxID: r.AnchorTxID,
			Transition: ct,
		}
		if ct.PayloadDigest != "" {
			if includePayloads {
				pBytes, found, pErr := s.OpenTracePayload(ctx, r.Shard, r.Seq, r.Level, principal)
				if pErr != nil {
					return nil, pErr
				}
				if found {
					tv.Payload = string(pBytes)
				} else {
					tv.PayloadPruned = true
				}
			} else if _, found, _ := s.db.GetTracePayload(r.Shard, r.Seq); !found {
				tv.PayloadPruned = true
			}
		}
		out = append(out, tv)
	}
	return out, nil
}

// InspectNoteLineage walks SQLite `WITH RECURSIVE` trace_edges from Note (shard, seq) back through
// every upstream ClassTrace transition, decrypting and verifying the chain.
func (s *Service) InspectNoteLineage(ctx context.Context, shard string, seq int64, includePayloads bool, principal policy.Principal) ([]TraceView, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("memory: service unavailable")
	}
	recs, err := s.db.GetNoteLineage(shard, seq, 32)
	if err != nil {
		return nil, err
	}
	return s.hydrateTraceViews(ctx, recs, includePayloads, principal)
}

// InspectSessionTraces returns verified ClassTrace transitions for (shard, sessionID) in chronological order.
func (s *Service) InspectSessionTraces(ctx context.Context, shard, sessionID string, includePayloads bool, limit int, principal policy.Principal) ([]TraceView, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("memory: service unavailable")
	}
	recs, err := s.db.ListSessionTraces(shard, sessionID, limit)
	if err != nil {
		return nil, err
	}
	return s.hydrateTraceViews(ctx, recs, includePayloads, principal)
}

// ListSpaceTraceViews returns recent verified ClassTrace transitions in shard (newest first).
func (s *Service) ListSpaceTraceViews(ctx context.Context, shard string, includePayloads bool, limit int, principal policy.Principal) ([]TraceView, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("memory: service unavailable")
	}
	recs, err := s.db.ListSpaceTraces(shard, limit)
	if err != nil {
		return nil, err
	}
	return s.hydrateTraceViews(ctx, recs, includePayloads, principal)
}

// CompactTraces prunes old or oversized side-payloads in trace_payloads while keeping 100% of
// CanonicalTransition hash chains and Space Merkle proofs valid forever.
func (s *Service) CompactTraces(olderThan time.Duration, maxMB int64) (deletedRows int, freedBytes int64, err error) {
	if s == nil || s.db == nil {
		return 0, 0, errors.New("memory: service unavailable")
	}
	var cutoff int64
	if olderThan > 0 {
		cutoff = time.Now().Add(-olderThan).Unix()
	}
	maxBytes := int64(-1)
	if maxMB >= 0 {
		maxBytes = maxMB << 20
	}
	return s.db.CompactTracePayloads(cutoff, maxBytes)
}

// populateAuditExecutionTraces automatically bundles linked non-Locked CanonicalTransition chains
// and their 0x02 SPV proofs into AuditBundle whenever cited Notes carry DerivedFromIDs lineage.
func (s *Service) populateAuditExecutionTraces(ctx context.Context, bundle *AuditBundle, principal policy.Principal, allowUnanchored bool) error {
	if s == nil || s.db == nil || bundle == nil {
		return nil
	}
	seenTraceKeys := make(map[string]bool)
	bySession := make(map[string][]core.CanonicalTransition)
	traceEv := make(map[string]AuditFragmentEvidence)

	for _, citeRef := range bundle.Receipt.FragmentRefs {
		if IsSystemShard(citeRef.Shard) {
			continue
		}
		lineageRecs, err := s.db.GetNoteLineage(citeRef.Shard, citeRef.Seq, 32)
		if err != nil || len(lineageRecs) == 0 {
			continue
		}
		// Group contiguous session spans so PrevTraceHash continuity verifies cleanly offline.
		sessionsToLoad := make(map[string]string) // space+"\x00"+sessionID -> space
		for _, lr := range lineageRecs {
			if lr.Level >= LockedNoteLevel {
				continue // never disclose Locked L80+ traces in a shareable receipt bundle
			}
			if lr.SessionID != "" {
				sessionsToLoad[lr.Shard+"\x00"+lr.SessionID] = lr.Shard
			}
		}
		for sk, sp := range sessionsToLoad {
			sessID := strings.SplitN(sk, "\x00", 2)[1]
			sessRecs, sErr := s.db.ListSessionTraces(sp, sessID, 256)
			if sErr != nil || len(sessRecs) == 0 {
				continue
			}
			var steps []core.CanonicalTransition
			chainClean := true
			for _, sr := range sessRecs {
				if sr.Level >= LockedNoteLevel {
					chainClean = false
					break
				}
				evKey := fmt.Sprintf("%s#%d", sr.Shard, sr.Seq)
				if !seenTraceKeys[evKey] {
					ev, eErr := s.buildAuditFragmentEvidence(ctx, reasoning.FragmentRef{Shard: sr.Shard, Seq: sr.Seq}, principal, allowUnanchored)
					if eErr != nil {
						return eErr
					}
					ev.RecordClass = core.RecordClassTrace
					seenTraceKeys[evKey] = true
					traceEv[evKey] = ev
				}
				ct, oErr := s.OpenTraceTransition(ctx, sr, principal)
				if oErr != nil {
					return oErr
				}
				steps = append(steps, ct)
			}
			if chainClean && len(steps) > 0 {
				bySession[sp+":"+sessID] = steps
			}
		}
	}
	if len(bySession) > 0 {
		bundle.ExecutionTraces = bySession
		bundle.TraceEvidence = traceEv
	}
	return nil
}
