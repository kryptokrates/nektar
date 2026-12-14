package memory

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/bsv-blockchain/go-sdk/chainhash"
	"github.com/bsv-blockchain/go-sdk/script"
	"github.com/bsv-blockchain/go-sdk/transaction"
	sdkwallet "github.com/bsv-blockchain/go-sdk/wallet"
	"github.com/lightwebinc/bcommon/carrier"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/lattice"
	"github.com/kryptokrates/nektar/internal/verifycore"
	nwallet "github.com/kryptokrates/nektar/internal/wallet"
)

const (
	kvIdentityBfingerProof = "identity:bfinger_proof"
	kvBfingerState         = "identity:bfinger_state"
	kvBfingerPostage       = "identity:bfinger_postage"
	kvMarketCarrierPostage = "overlay:market_carrier_postage"
	kvBeefcatPostage       = "overlay:beefcat_postage"
)

// SignerFingerProof returns the node's persisted offline-verifiable LightBSV `bfinger` handle proof, if registered.
func (s *Service) SignerFingerProof() *core.BfingerHandleProof {
	if s == nil || s.db == nil {
		return nil
	}
	var fp core.BfingerHandleProof
	ok, err := s.db.GetJSON(kvIdentityBfingerProof, &fp)
	if err != nil || !ok || strings.TrimSpace(fp.Handle) == "" || fp.TokenBEEFHex == "" || fp.CarrierBEEFHex == "" {
		return nil
	}
	return &fp
}

// SetSignerFingerProof verifies and persists an offline-verifiable LightBSV `bfinger` handle proof for this node.
func (s *Service) SetSignerFingerProof(ctx context.Context, fp *core.BfingerHandleProof) error {
	if s == nil || s.db == nil {
		return errors.New("memory: database unavailable")
	}
	if fp == nil {
		return s.db.SetJSON(kvIdentityBfingerProof, core.BfingerHandleProof{})
	}
	var wantPub string
	if s.port != nil {
		wantPub = strings.ToLower(strings.TrimSpace(s.port.IdentityPubHex()))
		if wantPub == "" {
			if pub, err := s.port.SigningPubKey(ctx); err == nil && pub != nil {
				wantPub = hex.EncodeToString(pub.Compressed())
			}
		}
	}
	if err := verifycore.VerifyBfingerHandleProof(ctx, fp, wantPub, nil, false); err != nil {
		return err
	}
	return s.db.SetJSON(kvIdentityBfingerProof, *fp)
}

// PublishBfingerHandle mints, settles, SPV-verifies, and persists a genuine LightBSV `bfinger` handle
// transition (`bfr\x01` unmined carrier + `bf\x01` state token) bound to the node's BRC-100 identity key.
func (s *Service) PublishBfingerHandle(ctx context.Context, handle string) (*core.BfingerHandleProof, error) {
	if s == nil || s.port == nil || s.db == nil {
		return nil, errors.New("memory: chain port and database required for bfinger handle publication")
	}
	cleanHandle := strings.ToLower(strings.TrimSpace(handle))
	if cleanHandle == "" {
		return nil, errors.New("memory: bfinger handle is required")
	}
	idPubHex := strings.ToLower(strings.TrimSpace(s.port.IdentityPubHex()))
	if idPubHex == "" {
		pub, err := s.port.SigningPubKey(ctx)
		if err != nil || pub == nil {
			return nil, fmt.Errorf("memory: resolve identity pubkey: %w", err)
		}
		idPubHex = hex.EncodeToString(pub.Compressed())
	}
	prod, err := bstack.NewBfingerProducer(bstack.BfingerProducerConfig{
		IdentityPubHex: idPubHex,
		Wallet:         s.port.WalletInterface(),
		FundTree:       s.makeCarrierTreeFunder("bfinger", bstack.DefaultBfingerTreeWidth, bstack.DefaultBfingerFundSats),
		SettleToken: func(ctx context.Context, tokTx *transaction.Transaction) (*transaction.MerklePath, uint32, error) {
			var inSats, outSats uint64
			for _, in := range tokTx.Inputs {
				if src := in.SourceTxOutput(); src != nil {
					inSats += src.Satoshis
				}
			}
			for _, out := range tokTx.Outputs {
				if out != nil {
					outSats += out.Satoshis
				}
			}
			var feeSats uint64
			if inSats > outSats {
				feeSats = inSats - outSats
			}
			if _, bErr := s.port.Broadcast(ctx, tokTx, feeSats, inSats); bErr != nil {
				return nil, 0, bErr
			}
			var h uint32
			if tokTx.MerklePath != nil {
				h = tokTx.MerklePath.BlockHeight
			}
			return tokTx.MerklePath, h, nil
		},
		LookupProof: s.port.ProofLocal,
		VerifyRoot: func(ctx context.Context, root *chainhash.Hash, height uint32) bool {
			if s.port.Tracker() == nil {
				return true
			}
			ok, vErr := s.port.Tracker().IsValidRootForHeight(ctx, root, height)
			return vErr == nil && ok
		},
		PublishTopic: s.publishOverlayTopic,
		LoadState: func() (bstack.PersistedBfingerState, bool) {
			var st bstack.PersistedBfingerState
			ok, lErr := s.db.GetJSON(kvBfingerState, &st)
			return st, lErr == nil && ok
		},
		SaveState: func(st bstack.PersistedBfingerState) error {
			return s.db.SetJSON(kvBfingerState, st)
		},
		LoadPostage: func() (bstack.PersistedCarrierTrees, bool) {
			var st bstack.PersistedCarrierTrees
			ok, lErr := s.db.GetJSON(kvBfingerPostage, &st)
			return st, lErr == nil && ok
		},
		SavePostage: func(st bstack.PersistedCarrierTrees) error {
			return s.db.SetJSON(kvBfingerPostage, st)
		},
	})
	if err != nil {
		return nil, err
	}
	res, err := prod.PublishProfile(ctx, map[string]string{
		"handle":     cleanHandle,
		"messagebox": "nektar",
	})
	if err != nil {
		return nil, err
	}
	fp := &core.BfingerHandleProof{
		Handle:         cleanHandle,
		IdentityPubHex: idPubHex,
		Seq:            res.Seq,
		CarrierTxID:    res.CarrierTxID,
		TokenTxID:      res.TokenTxID,
		CarrierBEEFHex: hex.EncodeToString(res.CarrierBEEF),
		TokenBEEFHex:   hex.EncodeToString(res.TokenBEEF),
	}
	if err := verifycore.VerifyBfingerHandleProof(ctx, fp, idPubHex, s.port.Tracker(), false); err != nil {
		return nil, fmt.Errorf("memory: self-verify published bfinger handle proof: %w", err)
	}
	if err := s.db.SetJSON(kvIdentityBfingerProof, *fp); err != nil {
		return nil, err
	}
	return fp, nil
}

type bboxKeyRingWireEnvelope struct {
	SenderPubHex    string          `json:"senderPubHex"`
	RecipientPubHex string          `json:"recipientPubHex"`
	Sealed          json.RawMessage `json:"sealed"`
}

// SealKeyRingForRecipient wraps a signed GGM KeyRing inside a LightBSV `bbox` BRC-218 `box\x01`
// ECDH-sealed envelope addressed to `recipientPubHex`.
func (s *Service) SealKeyRingForRecipient(ctx context.Context, kr *lattice.KeyRing, recipientPubHex string) ([]byte, error) {
	if s == nil || s.port == nil || s.port.WalletInterface() == nil {
		return nil, errors.New("memory: BRC-100 wallet required for bbox KeyRing sealing")
	}
	senderPub := strings.ToLower(strings.TrimSpace(s.port.IdentityPubHex()))
	recipPub := strings.ToLower(strings.TrimSpace(recipientPubHex))
	sealed, err := lattice.SealKeyRingForRecipient(ctx, s.port.WalletInterface(), senderPub, recipPub, kr)
	if err != nil {
		return nil, err
	}
	return json.Marshal(bboxKeyRingWireEnvelope{
		SenderPubHex:    senderPub,
		RecipientPubHex: recipPub,
		Sealed:          sealed,
	})
}

// OpenSealedKeyRingWithWallet decrypts a `bbox` KeyRing wire envelope (produced by
// `Service.SealKeyRingForRecipient`) or bare `boxrec` payload using any caller-owned BRC-100
// `sdkwallet.Interface` — enabling self-sovereign agents to unseal their credentials offline
// without touching the issuer's server.
func OpenSealedKeyRingWithWallet(
	ctx context.Context,
	recipientWallet sdkwallet.Interface,
	recipientPubHex, fallbackSenderPubHex string,
	boxEnv []byte,
) (*lattice.KeyRing, error) {
	if recipientWallet == nil {
		return nil, errors.New("memory: BRC-100 wallet required to unseal KeyRing")
	}
	recip := strings.ToLower(strings.TrimSpace(recipientPubHex))
	var wire bboxKeyRingWireEnvelope
	if json.Unmarshal(boxEnv, &wire) == nil && len(wire.Sealed) > 0 && strings.TrimSpace(wire.SenderPubHex) != "" {
		if wire.RecipientPubHex != "" && recip != "" && !strings.EqualFold(wire.RecipientPubHex, recip) {
			return nil, fmt.Errorf("%w: sealed envelope recipient %s != wallet %s", ErrHolderMismatch, wire.RecipientPubHex, recip)
		}
		if recip == "" {
			recip = strings.ToLower(strings.TrimSpace(wire.RecipientPubHex))
		}
		return lattice.OpenSealedKeyRing(ctx, recipientWallet, wire.SenderPubHex, recip, wire.Sealed)
	}
	sender := strings.ToLower(strings.TrimSpace(fallbackSenderPubHex))
	if sender == "" {
		return nil, errors.New("memory: sealed KeyRing missing senderPubHex")
	}
	return lattice.OpenSealedKeyRing(ctx, recipientWallet, sender, recip, json.RawMessage(boxEnv))
}

// OpenSealedKeyRing decrypts a `bbox` BRC-218 `box\x01` sealed KeyRing envelope using this node's BRC-100 wallet.
func (s *Service) OpenSealedKeyRing(ctx context.Context, boxEnv []byte) (*lattice.KeyRing, error) {
	if s == nil || s.port == nil || s.port.WalletInterface() == nil {
		return nil, errors.New("memory: BRC-100 wallet required for bbox KeyRing decryption")
	}
	recipPub := strings.ToLower(strings.TrimSpace(s.port.IdentityPubHex()))
	return OpenSealedKeyRingWithWallet(ctx, s.port.WalletInterface(), recipPub, "", boxEnv)
}

// VaultKeyRingBsecret seals a GGM KeyRing into an owner-only LightBSV `bsecret` `ses\x01` self-vault record.
func (s *Service) VaultKeyRingBsecret(ctx context.Context, kr *lattice.KeyRing) ([]byte, error) {
	if s == nil || s.port == nil || s.port.WalletInterface() == nil {
		return nil, errors.New("memory: BRC-100 wallet required for bsecret KeyRing vaulting")
	}
	_, orgBytes, err := core.ParseStrictCompressedPubKey(s.port.IdentityPubHex())
	if err != nil {
		return nil, err
	}
	var ephemeralEpochKey [32]byte
	if _, err := rand.Read(ephemeralEpochKey[:]); err != nil {
		return nil, err
	}
	defer core.Zero32Array(&ephemeralEpochKey)
	rec, err := lattice.SealKeyRingBsecret(ctx, s.port.WalletInterface(), orgBytes, "self-vault", 1, ephemeralEpochKey, kr)
	if err != nil {
		return nil, err
	}
	return rec.Encode()
}

// RestoreKeyRingBsecret unseals a `bsecret` `ses\x01` owner-only KeyRing vault record.
func (s *Service) RestoreKeyRingBsecret(ctx context.Context, secretRec []byte) (*lattice.KeyRing, error) {
	if s == nil || s.port == nil || s.port.WalletInterface() == nil {
		return nil, errors.New("memory: BRC-100 wallet required for bsecret KeyRing restoration")
	}
	rec, err := bstack.DecodeBsecretRecord(secretRec)
	if err != nil {
		return nil, err
	}
	return lattice.OpenKeyRingBsecretAsOwner(ctx, s.port.WalletInterface(), rec)
}

// RevokeBorgMemberAndRotateEpoch removes `memberPubHex` from `groupID` (when non-empty), records the
// revocation in the §19 Sparse Merkle Tree (`__revocations__`), and atomically advances `shard`'s
// CLKA GGM lattice epoch so any KeyRing bounded to `MaxEpoch <= oldEpoch` mathematically cannot decrypt
// post-revocation commits.
func (s *Service) RevokeBorgMemberAndRotateEpoch(ctx context.Context, groupID, shard, memberPubHex string) (uint64, string, error) {
	if s == nil {
		return 0, "", errors.New("memory: nil service")
	}
	sh := strings.TrimSpace(shard)
	if sh == "" {
		sh = "default"
	}
	if err := ValidateShardName(sh, false); err != nil {
		return 0, "", err
	}
	cleanMember := strings.ToLower(strings.TrimSpace(memberPubHex))
	if _, _, err := core.ParseFastStrictPubKey(cleanMember); err != nil {
		return 0, "", fmt.Errorf("memory: invalid memberPubHex: %w", err)
	}
	if gid := strings.TrimSpace(groupID); gid != "" && s.groups != nil {
		if _, err := s.groups.RevokeMember(gid, cleanMember); err != nil {
			return 0, "", err
		}
	}
	smtRoot, err := s.RevokeKey(ctx, cleanMember, "borg_member_revoked")
	if err != nil {
		return 0, "", err
	}
	newEpoch, err := s.RotateLatticeEpoch(sh)
	if err != nil {
		return 0, "", err
	}
	s.MarkAccessPassesRevokedByMember(sh, cleanMember, "")
	return newEpoch, smtRoot, nil
}

// StoreArtifactInBstore persists a content-addressed `.zip` Law Book or `.receipt.json` `AuditBundle`
// inside the node's LightBSV `bstore` object store, returning its 64-hex SHA-256 object hash.
func (s *Service) StoreArtifactInBstore(data []byte) (string, error) {
	if s == nil || s.objects == nil {
		return "", errors.New("memory: bstore object store unavailable")
	}
	sum := sha256.Sum256(data)
	if err := s.objects.PutObject(sum, data); err != nil {
		return "", err
	}
	return hex.EncodeToString(sum[:]), nil
}

// LoadArtifactFromBstore retrieves and SHA-256-verifies a `.zip` Law Book or `AuditBundle` from `bstore`.
func (s *Service) LoadArtifactFromBstore(hashHex string) ([]byte, error) {
	if s == nil || s.objects == nil {
		return nil, errors.New("memory: bstore object store unavailable")
	}
	rawHash, err := hex.DecodeString(strings.ToLower(strings.TrimSpace(hashHex)))
	if err != nil || len(rawHash) != 32 {
		return nil, errors.New("memory: bstore hash must be 64-hex SHA-256")
	}
	var key [32]byte
	copy(key[:], rawHash)
	data, err := s.objects.GetObject(key)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("memory: bstore object %s not found", hashHex)
	}
	if sha256.Sum256(data) != key {
		return nil, errors.New("memory: bstore object SHA-256 integrity mismatch")
	}
	return data, nil
}

// StreamArtifactViaBeefcat chunks and SPV-signs an arbitrarily large (>64 KiB) Law Book `.zip` or
// `AuditBundle` into a LightBSV `BEEFCAT\x01` stream backed by mined carrier postage slots.
func (s *Service) StreamArtifactViaBeefcat(ctx context.Context, data []byte, w io.Writer, chunkBytes int) (*bstack.BeefcatSummary, error) {
	if s == nil || s.port == nil || s.db == nil {
		return nil, errors.New("memory: chain port and database required for beefcat streaming")
	}
	postage := s.newManagedCarrierPostage(kvBeefcatPostage, "beefcat", bstack.BeefcatCarrierParams, "", 8, 1)
	return bstack.SendBeefcatStream(ctx, bytes.NewReader(data), w, bstack.SendBeefcatOptions{
		Wallet:         s.port.WalletInterface(),
		IdentityPubHex: s.port.IdentityPubHex(),
		Postage:        postage,
		ChunkBytes:     chunkBytes,
	})
}

// ReceiveArtifactViaBeefcat verifies every carrier's PushDrop signature, stream continuity, and SPV
// funding ancestry in a `BEEFCAT\x01` stream before returning the reconstructed payload bytes.
func (s *Service) ReceiveArtifactViaBeefcat(ctx context.Context, r io.Reader, trustedPubsHex []string) ([]byte, *bstack.BeefcatSummary, error) {
	if s == nil || s.port == nil {
		return nil, nil, errors.New("memory: chain port required for beefcat SPV receive")
	}
	var out bytes.Buffer
	sum, err := bstack.ReceiveBeefcatStream(ctx, r, &out, s.port.Network(), s.port.Tracker(), trustedPubsHex)
	if err != nil {
		return nil, nil, err
	}
	return out.Bytes(), sum, nil
}

// PublishLawBookReleaseCarrier exports `shard` as a signed `.zip` Law Book, stores it in `bstore`,
// signs a canonical `KindLawBookRelease` (`ls_nektar`) record, mints an `nk\x02` PushDrop carrier,
// and publishes it to the shard's `tm_nektar_<net>_<nibble>` overlay lane (and BRC-223 `fabric` peers).
func (s *Service) PublishLawBookReleaseCarrier(ctx context.Context, shard string, priceSats uint64) (*bstack.SignedLawBookRelease, string, []byte, error) {
	if s == nil || s.port == nil {
		return nil, "", nil, errors.New("memory: chain port required")
	}
	zipBytes, man, err := s.ExportLawBookZip(ctx, shard, nil)
	if err != nil {
		return nil, "", nil, err
	}
	bstoreHash := ""
	if s.objects != nil {
		if h, sErr := s.StoreArtifactInBstore(zipBytes); sErr == nil {
			bstoreHash = h
		}
	}
	pubHex := strings.ToLower(strings.TrimSpace(s.port.IdentityPubHex()))
	if pubHex == "" {
		return nil, "", nil, errors.New("memory: BRC-100 identity pubkey unavailable")
	}
	relID, err := core.NewTraceUUIDv7()
	if err != nil {
		return nil, "", nil, err
	}
	netTok := bstack.NetTopicToken(s.port.Network())
	ad := bstack.LawBookReleaseAd{
		ReleaseID:     relID,
		Pub:           pubHex,
		Net:           s.port.Network(),
		Shard:         man.Shard,
		ABoxRoot:      man.ABoxRoot,
		RulesRoot:     man.RulesRoot,
		PolicyRoot:    man.PolicyRoot,
		BstoreHashHex: bstoreHash,
		PriceSats:     priceSats,
		Exp:           time.Now().Add(24 * time.Hour).UnixMilli(),
	}
	rawCBOR, err := ad.EncodeCanonicalCBOR()
	if err != nil {
		return nil, "", nil, err
	}
	sigHex, err := bstack.SignArtifactRawWithWallet(ctx, s.port.WalletInterface(), ad.DomainTag(), rawCBOR)
	if err != nil {
		return nil, "", nil, err
	}
	signed := bstack.SignedLawBookRelease{Release: ad, Sig: sigHex, RawCBOR: rawCBOR}
	mp, err := bstack.NewLawBookReleasePayload(signed)
	if err != nil {
		return nil, "", nil, err
	}
	topic := fmt.Sprintf("tm_nektar_%s_%s", netTok, bstack.LaneNibble(man.Shard))
	beef, err := s.mintAndPublishMarketCarrier(ctx, topic, mp)
	if err != nil {
		return nil, "", nil, err
	}
	return &signed, topic, beef, nil
}

// PublishAdjudicationHeadCarrier signs the latest `AdjudicationTransition` on `shard` as a canonical
// `KindAdjudicationHead` (`ls_nektar`) record, mints an `nk\x02` PushDrop carrier, and broadcasts it
// onto `tm_nektar_<net>_<nibble>` for Hub overlay & BRC-223 `fabric` multicast replication.
func (s *Service) PublishAdjudicationHeadCarrier(ctx context.Context, shard string) (*bstack.SignedAdjudicationHead, string, []byte, error) {
	if s == nil || s.port == nil {
		return nil, "", nil, errors.New("memory: chain port required")
	}
	sh := strings.TrimSpace(shard)
	if sh == "" {
		sh = "default"
	}
	list, err := s.ListAdjudicationTransitions(sh)
	if err != nil || len(list) == 0 {
		return nil, "", nil, fmt.Errorf("memory: no adjudication transitions on shard %q", sh)
	}
	tip := list[len(list)-1]
	pubHex := strings.ToLower(strings.TrimSpace(s.port.IdentityPubHex()))
	if pubHex == "" {
		return nil, "", nil, errors.New("memory: BRC-100 identity pubkey unavailable")
	}
	ad := bstack.AdjudicationHeadAd{
		Pub:               pubHex,
		Net:               s.port.Network(),
		Shard:             sh,
		Seq:               int64(tip.Seq), // #nosec G115 -- monotonic step counter
		PostStateRoot:     tip.PostStateRoot,
		RulesRoot:         tip.RulesRoot,
		PolicyRoot:        tip.PolicyRoot,
		ClearanceRoot:     tip.ClearanceRoot,
		RevocationSMTRoot: tip.RevocationSMTRoot,
		Verdict:           string(tip.Verdict),
		AnchorTxID:        tip.AnchorTxID,
		Exp:               time.Now().Add(24 * time.Hour).UnixMilli(),
	}
	rawCBOR, err := ad.EncodeCanonicalCBOR()
	if err != nil {
		return nil, "", nil, err
	}
	sigHex, err := bstack.SignArtifactRawWithWallet(ctx, s.port.WalletInterface(), ad.DomainTag(), rawCBOR)
	if err != nil {
		return nil, "", nil, err
	}
	signed := bstack.SignedAdjudicationHead{Head: ad, Sig: sigHex, RawCBOR: rawCBOR}
	mp, err := bstack.NewAdjudicationHeadPayload(signed)
	if err != nil {
		return nil, "", nil, err
	}
	topic := fmt.Sprintf("tm_nektar_%s_%s", bstack.NetTopicToken(s.port.Network()), bstack.LaneNibble(sh))
	beef, err := s.mintAndPublishMarketCarrier(ctx, topic, mp)
	if err != nil {
		return nil, "", nil, err
	}
	return &signed, topic, beef, nil
}

func (s *Service) mintAndPublishMarketCarrier(ctx context.Context, topic string, mp bstack.MarketPayload) ([]byte, error) {
	payloadBytes, err := bstack.EncodePayload(mp)
	if err != nil {
		return nil, err
	}
	postage := s.newManagedCarrierPostage(kvMarketCarrierPostage, "nektar-carrier", bstack.MarketCarrierParams, topic, 8, 1)
	slotTx, slotVout, err := postage.SpendSlot(ctx, s.port.WalletInterface())
	if err != nil {
		return nil, err
	}
	carrierTx, err := carrier.Mint(ctx, s.port.WalletInterface(), bstack.Originator, bstack.MarketCarrierParams, payloadBytes, slotTx, slotVout)
	if err != nil {
		return nil, err
	}
	if len(carrierTx.Inputs) > 0 && carrierTx.Inputs[0].SourceTransaction == nil {
		carrierTx.Inputs[0].SourceTransaction = slotTx
	}
	beef, err := carrierTx.AtomicBEEF(false)
	if err != nil {
		return nil, err
	}
	if err := s.publishOverlayTopic(ctx, topic, beef); err != nil {
		return nil, err
	}
	return beef, nil
}

func (s *Service) publishOverlayTopic(ctx context.Context, topic string, beef []byte) error {
	s.auditMu.RLock()
	pubFn := s.auditPublish
	s.auditMu.RUnlock()
	if pubFn == nil {
		return nil
	}
	return pubFn(ctx, topic, beef)
}

func (s *Service) makeCarrierTreeFunder(label string, defaultWidth int, outputSats uint64) bstack.CarrierFundFunc {
	return func(ctx context.Context, fundLock *script.Script, count int) (*transaction.Transaction, *transaction.MerklePath, uint32, error) {
		if count <= 0 {
			count = defaultWidth
		}
		outs := bstack.BuildCarrierTreeOutputs(fundLock, count, outputSats)
		spec := &nwallet.OutputTagSpec{
			Basket:             nwallet.BasketCarriers,
			Tags:               []string{label, "slot"},
			CustomInstructions: fmt.Sprintf(`{"v":1,"kind":"%s-slot","width":%d}`, label, count),
			ApplyToAll:         true,
		}
		tx, _, feeSats, spendSats, fErr := s.port.BuildFundedTxWithBasket(ctx, outs, "nektar "+label+" carrier funding tree", []string{label, "carrier"}, spec)
		if fErr != nil {
			return nil, nil, 0, fErr
		}
		if _, fErr = s.port.Broadcast(ctx, tx, feeSats, spendSats); fErr != nil {
			return nil, nil, 0, fErr
		}
		var mp *transaction.MerklePath
		var h uint32
		if tx.MerklePath != nil {
			mp = tx.MerklePath
			h = mp.BlockHeight
		}
		return tx, mp, h, nil
	}
}

func (s *Service) newManagedCarrierPostage(kvKey, label string, params carrier.Params, topic string, width int, sats uint64) *bstack.CarrierPostage {
	return bstack.NewCarrierPostage(bstack.CarrierPostageConfig{
		IdentityPubHex: s.port.IdentityPubHex(),
		Params:         params,
		Topic:          topic,
		Width:          width,
		OutputSats:     sats,
		Fund:           s.makeCarrierTreeFunder(label, width, sats),
		LookupProof:    s.port.ProofLocal,
		VerifyRoot: func(ctx context.Context, root *chainhash.Hash, height uint32) bool {
			if s.port.Tracker() == nil {
				return true
			}
			ok, vErr := s.port.Tracker().IsValidRootForHeight(ctx, root, height)
			return vErr == nil && ok
		},
		LoadState: func() (bstack.PersistedCarrierTrees, bool) {
			var st bstack.PersistedCarrierTrees
			ok, lErr := s.db.GetJSON(kvKey, &st)
			return st, lErr == nil && ok
		},
		SaveState: func(st bstack.PersistedCarrierTrees) error {
			return s.db.SetJSON(kvKey, st)
		},
		PublishTree: func(ctx context.Context, tp string, treeBEEF []byte) {
			if tp != "" {
				_ = s.publishOverlayTopic(ctx, tp, treeBEEF)
			}
		},
	})
}
