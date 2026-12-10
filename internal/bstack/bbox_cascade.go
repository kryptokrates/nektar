package bstack

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/lightwebinc/bbox/boxrec"

	"github.com/kryptokrates/nektar/internal/core"
)

const (
	// BboxCascadeBox is the LightBSV `bbox` box name (`boxrec.CheckBox("cascade") == nil`)
	// carrying BRC-169 signed + BRC-78 encrypted AORG cascade notifications.
	BboxCascadeBox = "cascade"

	// BboxCascadeExt is the application extension member (`boxrec.Plaintext.Extension("nektarCascade")`)
	// carrying structured cascade lineage & diff coordinates inside encrypted `boxrec.Plaintext`.
	BboxCascadeExt = "nektarCascade"

	// DefaultBboxCascadeOffice is the default normalized BRC-87 office name for cascade notifications.
	DefaultBboxCascadeOffice = "nektar_cascade"
)

// BboxCascadeNoticeSpec describes one AORG dependent-note cascade update or review alert
// sealed inside a LightBSV `bbe\x01` `boxrec.Envelope`.
type BboxCascadeNoticeSpec struct {
	Status           string `json:"status"` // "updated" | "needs_review"
	PremiseShard     string `json:"premiseShard"`
	OldPremiseSeq    int64  `json:"oldPremiseSeq"`
	NewPremiseSeq    int64  `json:"newPremiseSeq,omitempty"`
	OldPremiseHDP    string `json:"oldPremiseHdp,omitempty"`
	NewPremiseHDP    string `json:"newPremiseHdp,omitempty"`
	DerivedShard     string `json:"derivedShard"`
	OldDerivedSeq    int64  `json:"oldDerivedSeq"`
	NewDerivedSeq    int64  `json:"newDerivedSeq,omitempty"`
	PrevRev          int    `json:"prevRev,omitempty"`
	NewRev           int    `json:"newRev,omitempty"`
	OldEntity        string `json:"oldEntity,omitempty"`
	NewEntity        string `json:"newEntity,omitempty"`
	Summary          string `json:"summary"`
	Reason           string `json:"reason,omitempty"`
	PremiseStoreRoot string `json:"premiseStoreRoot,omitempty"`
	CommitHash       string `json:"commitHash,omitempty"`
}

func buildCascadePlainBody(spec BboxCascadeNoticeSpec) string {
	sum := strings.TrimSpace(spec.Summary)
	if len(sum) > 240 {
		sum = sum[:240] + "…"
	}
	if spec.Status == "updated" {
		if spec.OldEntity != "" && spec.NewEntity != "" {
			return fmt.Sprintf("Linked note updated (%s -> %s): %s", spec.OldEntity, spec.NewEntity, sum)
		}
		return "Linked note updated: " + sum
	}
	return "Linked note needs review (source changed): " + sum
}

func populateCascadeExtObject(spec BboxCascadeNoticeSpec) *boxrec.Object {
	ext := &boxrec.Object{}
	ext.Set("status", strings.TrimSpace(spec.Status))
	ext.Set("premiseShard", strings.TrimSpace(spec.PremiseShard))
	ext.Set("oldPremiseSeq", boxrec.Int(spec.OldPremiseSeq))
	if spec.NewPremiseSeq > 0 {
		ext.Set("newPremiseSeq", boxrec.Int(spec.NewPremiseSeq))
	}
	if spec.OldPremiseHDP != "" {
		ext.Set("oldPremiseHdp", strings.ToLower(strings.TrimSpace(spec.OldPremiseHDP)))
	}
	if spec.NewPremiseHDP != "" {
		ext.Set("newPremiseHdp", strings.ToLower(strings.TrimSpace(spec.NewPremiseHDP)))
	}
	ext.Set("derivedShard", strings.TrimSpace(spec.DerivedShard))
	ext.Set("oldDerivedSeq", boxrec.Int(spec.OldDerivedSeq))
	if spec.NewDerivedSeq > 0 {
		ext.Set("newDerivedSeq", boxrec.Int(spec.NewDerivedSeq))
	}
	if spec.PrevRev > 0 {
		ext.Set("prevRev", boxrec.Int(spec.PrevRev))
	}
	if spec.NewRev > 0 {
		ext.Set("newRev", boxrec.Int(spec.NewRev))
	}
	if spec.OldEntity != "" {
		ext.Set("oldEntity", strings.TrimSpace(spec.OldEntity))
	}
	if spec.NewEntity != "" {
		ext.Set("newEntity", strings.TrimSpace(spec.NewEntity))
	}
	if spec.Summary != "" {
		ext.Set("summary", strings.TrimSpace(spec.Summary))
	}
	if spec.Reason != "" {
		ext.Set("reason", strings.TrimSpace(spec.Reason))
	}
	if spec.PremiseStoreRoot != "" {
		ext.Set("premiseStoreRoot", strings.ToLower(strings.TrimSpace(spec.PremiseStoreRoot)))
	}
	if spec.CommitHash != "" {
		ext.Set("commitHash", strings.ToLower(strings.TrimSpace(spec.CommitHash)))
	}
	return ext
}

// SealNativeBboxCascadeNotice seals spec into a canonical LightBSV `bbe\x01` `boxrec.Envelope`
// (BRC-169 signed under `[1, "bbox message"]` key `"signature"` and BRC-78 encrypted to toPubHex).
// It returns the validated Envelope, its canonical CBOR bytes, and its 32-byte commitment hash.
func SealNativeBboxCascadeNotice(
	ctx context.Context,
	w boxrec.Sealer,
	office, fromPubHex, toPubHex string,
	spec BboxCascadeNoticeSpec,
	created, expires uint64,
) (*boxrec.Envelope, []byte, [32]byte, error) {
	var zero [32]byte
	if w == nil {
		return nil, nil, zero, errors.New("bbox cascade: sealer wallet required")
	}
	if spec.Status != "updated" && spec.Status != "needs_review" {
		return nil, nil, zero, fmt.Errorf("bbox cascade: invalid status %q", spec.Status)
	}
	if strings.TrimSpace(spec.PremiseShard) == "" || spec.OldPremiseSeq <= 0 ||
		strings.TrimSpace(spec.DerivedShard) == "" || spec.OldDerivedSeq <= 0 {
		return nil, nil, zero, errors.New("bbox cascade: premise and derived coordinates required")
	}
	_, fromBytes, err := core.ParseStrictCompressedPubKey(fromPubHex)
	if err != nil {
		return nil, nil, zero, fmt.Errorf("bbox cascade: invalid sender pubkey: %w", err)
	}
	_, toBytes, err := core.ParseStrictCompressedPubKey(toPubHex)
	if err != nil {
		return nil, nil, zero, fmt.Errorf("bbox cascade: invalid recipient pubkey: %w", err)
	}
	if created == 0 {
		created = 1
	}
	if expires != 0 && expires <= created {
		expires = created + 7*24*3600
	}
	if strings.TrimSpace(office) == "" {
		office = DefaultBboxCascadeOffice
	}

	doc := &boxrec.Object{}
	doc.Set(boxrec.PlainBody, buildCascadePlainBody(spec))
	doc.Set(BboxCascadeExt, populateCascadeExtObject(spec))
	canonPlain, err := boxrec.EncodePlaintext(doc)
	if err != nil {
		return nil, nil, zero, fmt.Errorf("bbox cascade: encode plaintext: %w", err)
	}
	env, envCBOR, err := sealCanonicalBboxDoc(ctx, w, office, BboxCascadeBox, fromBytes, toBytes, canonPlain, created, expires)
	if err != nil {
		return nil, nil, zero, err
	}
	commitment := sha256.Sum256(envCBOR)
	return env, envCBOR, commitment, nil
}

// ParseBboxCascadeExtension extracts a BboxCascadeNoticeSpec from `pt.Extension("nektarCascade")`.
func ParseBboxCascadeExtension(pt *boxrec.Plaintext) (BboxCascadeNoticeSpec, error) {
	if pt == nil {
		return BboxCascadeNoticeSpec{}, errors.New("bbox cascade: nil plaintext")
	}
	ext, ok := pt.Extension(BboxCascadeExt)
	if !ok || ext == nil {
		return BboxCascadeNoticeSpec{}, errors.New("bbox cascade: missing nektarCascade extension")
	}
	strField := func(k string) string {
		if v, exists := ext.Get(k); exists {
			if s, sOK := v.(string); sOK {
				return strings.TrimSpace(s)
			}
		}
		return ""
	}
	intField := func(k string) int64 {
		if v, exists := ext.Get(k); exists {
			if n, nOK := v.(boxrec.Int); nOK {
				return int64(n)
			}
		}
		return 0
	}
	spec := BboxCascadeNoticeSpec{
		Status:           strField("status"),
		PremiseShard:     strField("premiseShard"),
		OldPremiseSeq:    intField("oldPremiseSeq"),
		NewPremiseSeq:    intField("newPremiseSeq"),
		OldPremiseHDP:    strField("oldPremiseHdp"),
		NewPremiseHDP:    strField("newPremiseHdp"),
		DerivedShard:     strField("derivedShard"),
		OldDerivedSeq:    intField("oldDerivedSeq"),
		NewDerivedSeq:    intField("newDerivedSeq"),
		PrevRev:          int(intField("prevRev")),
		NewRev:           int(intField("newRev")),
		OldEntity:        strField("oldEntity"),
		NewEntity:        strField("newEntity"),
		Summary:          strField("summary"),
		Reason:           strField("reason"),
		PremiseStoreRoot: strField("premiseStoreRoot"),
		CommitHash:       strField("commitHash"),
	}
	if (spec.Status != "updated" && spec.Status != "needs_review") ||
		spec.PremiseShard == "" || spec.OldPremiseSeq <= 0 ||
		spec.DerivedShard == "" || spec.OldDerivedSeq <= 0 {
		return BboxCascadeNoticeSpec{}, errors.New("bbox cascade: invalid nektarCascade fields")
	}
	return spec, nil
}

// OpenNativeBboxCascadeNotice decodes a canonical `bbe\x01` CBOR envelope, verifies its BRC-169
// signature (`boxrec.CheckContent`), decrypts its BRC-78 ciphertext (`boxrec.Open`) for expectedToPubHex,
// and parses the structured BboxCascadeNoticeSpec.
func OpenNativeBboxCascadeNotice(
	ctx context.Context,
	w boxrec.Decrypter,
	expectedToPubHex string,
	envCBOR []byte,
) (BboxCascadeNoticeSpec, *boxrec.Envelope, [32]byte, error) {
	var zero [32]byte
	if w == nil {
		return BboxCascadeNoticeSpec{}, nil, zero, errors.New("bbox cascade: decrypter wallet required")
	}
	_, toBytes, err := core.ParseStrictCompressedPubKey(expectedToPubHex)
	if err != nil {
		return BboxCascadeNoticeSpec{}, nil, zero, fmt.Errorf("bbox cascade: invalid recipient pubkey: %w", err)
	}
	env, err := boxrec.DecodeEnvelope(envCBOR)
	if err != nil {
		return BboxCascadeNoticeSpec{}, nil, zero, fmt.Errorf("bbox cascade: decode envelope: %w", err)
	}
	if env.Box != BboxCascadeBox {
		return BboxCascadeNoticeSpec{}, nil, zero, fmt.Errorf("bbox cascade: unexpected box %q", env.Box)
	}
	if !bytes.Equal(env.To, toBytes) {
		return BboxCascadeNoticeSpec{}, nil, zero, errors.New("bbox cascade: envelope recipient mismatch")
	}
	checked, err := boxrec.CheckContent(env)
	if err != nil {
		return BboxCascadeNoticeSpec{}, nil, zero, fmt.Errorf("bbox cascade: check content: %w", err)
	}
	canonPlain, err := boxrec.Open(ctx, w, Originator, checked, env.From)
	if err != nil {
		return BboxCascadeNoticeSpec{}, nil, zero, fmt.Errorf("bbox cascade: decrypt envelope: %w", err)
	}
	pt, err := boxrec.ParsePlaintext(canonPlain)
	if err != nil {
		return BboxCascadeNoticeSpec{}, nil, zero, fmt.Errorf("bbox cascade: parse plaintext: %w", err)
	}
	spec, err := ParseBboxCascadeExtension(pt)
	if err != nil {
		return BboxCascadeNoticeSpec{}, nil, zero, err
	}
	return spec, env, sha256.Sum256(envCBOR), nil
}

// EncodeNativeBboxCascadeReceipt encodes a canonical LightBSV `bbr\x01` `boxrec.Receipt`
// acknowledging 1..64 cascade envelope 32-byte commitment hashes.
func EncodeNativeBboxCascadeReceipt(office, byPubHex string, commitmentHexes []string, created uint64) ([]byte, error) {
	_, byBytes, err := core.ParseStrictCompressedPubKey(byPubHex)
	if err != nil {
		return nil, fmt.Errorf("bbox cascade receipt: invalid recipient pubkey: %w", err)
	}
	if strings.TrimSpace(office) == "" {
		office = DefaultBboxCascadeOffice
	}
	seen := make(map[[32]byte]struct{}, len(commitmentHexes))
	acks := make([][32]byte, 0, min(len(commitmentHexes), boxrec.MaxAcks))
	for _, hx := range commitmentHexes {
		raw, dErr := hex.DecodeString(strings.ToLower(strings.TrimSpace(hx)))
		if dErr != nil || len(raw) != 32 {
			return nil, fmt.Errorf("bbox cascade receipt: invalid 64-hex commitment %q", hx)
		}
		var c [32]byte
		copy(c[:], raw)
		if _, dup := seen[c]; dup {
			continue
		}
		seen[c] = struct{}{}
		acks = append(acks, c)
		if len(acks) >= boxrec.MaxAcks {
			break
		}
	}
	if len(acks) == 0 {
		return nil, boxrec.ErrAcks
	}
	slices.SortFunc(acks, func(a, b [32]byte) int {
		return bytes.Compare(a[:], b[:])
	})
	if created == 0 {
		created = 1
	}
	rec := &boxrec.Receipt{
		Office:  NormalizeBboxOffice(office),
		By:      byBytes,
		Acks:    acks,
		Created: created,
	}
	return rec.Encode()
}

// DecodeNativeBboxCascadeReceipt decodes and validates a canonical `bbr\x01` `boxrec.Receipt`
// and returns the acknowledged 64-hex commitment strings.
func DecodeNativeBboxCascadeReceipt(raw []byte, expectedOffice, expectedByPubHex string) ([]string, error) {
	_, byBytes, err := core.ParseStrictCompressedPubKey(expectedByPubHex)
	if err != nil {
		return nil, fmt.Errorf("bbox cascade receipt: invalid expected pubkey: %w", err)
	}
	rec, err := boxrec.DecodeReceipt(raw)
	if err != nil {
		return nil, fmt.Errorf("bbox cascade receipt: decode: %w", err)
	}
	if !bytes.Equal(rec.By, byBytes) {
		return nil, errors.New("bbox cascade receipt: signer pubkey mismatch")
	}
	if strings.TrimSpace(expectedOffice) != "" && rec.Office != NormalizeBboxOffice(expectedOffice) {
		return nil, fmt.Errorf("bbox cascade receipt: office %q != %q", rec.Office, NormalizeBboxOffice(expectedOffice))
	}
	out := make([]string, 0, len(rec.Acks))
	for _, a := range rec.Acks {
		out = append(out, hex.EncodeToString(a[:]))
	}
	return out, nil
}
