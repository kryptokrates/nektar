package server

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/policy"
)

// ProvisionClearanceInput derives a downward-only CLKA clearance bundle for (shard, maxLevel, domains).
type ProvisionClearanceInput struct {
	Shard           string               `json:"shard"`
	MaxLevel        int                  `json:"maxLevel"`
	Domains         []string             `json:"domains,omitempty"`
	DomainEdges     []lattice.DomainEdge `json:"domainEdges,omitempty"`
	RecipientPubHex string               `json:"recipientPubHex,omitempty"`
}

// RotateLatticeInput bumps a shard's CLKA encryption epoch so future writes use fresh keys.
type RotateLatticeInput struct {
	Shard string `json:"shard"`
}

// AuthorizeToolInput evaluates a dry-run PolicyDAG + DeonticOntology authorization check.
type AuthorizeToolInput struct {
	Principal policy.Principal `json:"principal"`
	Action    string           `json:"action"`
	Resource  policy.Resource  `json:"resource"`
}

type BorgGroupInput struct {
	Op                   string            `json:"op"`
	GroupID              string            `json:"groupId"`
	Name                 string            `json:"name,omitempty"`
	PubHex               string            `json:"pubHex,omitempty"`
	Role                 string            `json:"role,omitempty"`
	Hall                 string            `json:"hall,omitempty"`
	OrgPubHex            string            `json:"orgPubHex,omitempty"`
	Hosts                []string          `json:"hosts,omitempty"`
	Epoch                int64             `json:"epoch,omitempty"`
	RecipientEpochKeyHex string            `json:"recipientEpochKeyHex,omitempty"`
	BsecretRecordCBORHex string            `json:"bsecretRecordCborHex,omitempty"`
	Principal            *policy.Principal `json:"principal,omitempty"`
}

// ExecAuthorize evaluates the active PolicyDAG and DeonticOntology policy set and returns a signed decision receipt.
func (tb *Toolbox) ExecAuthorize(ctx context.Context, in AuthorizeToolInput) (map[string]any, error) {
	if err := requireOperatorForJudgeTool(ctx, "authorize"); err != nil {
		return nil, err
	}
	pc := tb.mem.PolicyCommit()
	dec, err := tb.mem.AuthorizeAction(in.Principal, in.Action, in.Resource)
	if err != nil {
		return nil, err
	}
	rcp := policy.MakeReceipt(in.Principal, in.Action, in.Resource, pc, dec.Allow)
	if tb.mem.Chain() != nil && tb.mem.Chain().WalletInterface() != nil {
		signCtx := ctx
		var cancel context.CancelFunc
		if strings.EqualFold(strings.TrimSpace(tb.mem.Chain().WalletMode()), "client") {
			signCtx, cancel = context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
		}
		if sErr := policy.SignDecisionReceipt(signCtx, tb.mem.Chain().WalletInterface(), "nektar", &rcp); sErr != nil {
			return nil, fmt.Errorf("authorize: sign decision receipt: %w", sErr)
		}
	}
	rawIn, _ := json.Marshal(in)
	var shards []string
	if in.Resource.Shard != "" {
		shards = []string{in.Resource.Shard}
	}
	if dt, dErr := tb.mem.RecordDecision(ctx, judge.DecisionInput{
		Action:     "authorize:" + in.Action,
		Shards:     shards,
		InputBytes: rawIn,
	}); dErr == nil && dt != nil {
		return map[string]any{"decision": dec, "receipt": rcp, "decisionHash": dt.DecisionHash}, nil
	}
	return map[string]any{"decision": dec, "receipt": rcp}, nil
}

// ExecBorgGroupCtx enforces operator authentication before mutating, binding on-chain Borg halls,
// or exchanging `bsecret` `ses\x01` epoch records across team nodes.
func (tb *Toolbox) ExecBorgGroupCtx(ctx context.Context, in BorgGroupInput) (any, error) {
	cc := CallerContextFor(ctx, policy.Principal{})
	if !cc.IsOperator {
		return nil, errors.New("operator token required for borgGroup")
	}
	if cc.FromHTTP {
		p := cc.Principal
		in.Principal = &p
	}
	princ := policy.Principal{Type: "Agent", ID: "owner", Level: 100}
	if in.Principal != nil && in.Principal.ID != "" {
		princ = *in.Principal
	}
	switch in.Op {
	case "bindHall":
		hall := strings.TrimSpace(in.Hall)
		if hall == "" {
			hall = bstack.NormalizeBorgHall("nektar")
		}
		orgPub := strings.TrimSpace(in.OrgPubHex)
		if orgPub == "" && tb.mem.Chain() != nil {
			orgPub = tb.mem.Chain().IdentityPubHex()
		}
		hosts := append([]string(nil), in.Hosts...)
		if len(hosts) == 0 && tb.disc != nil {
			hosts = tb.disc.ActiveHosts()
		}
		if tb.mem.Chain() == nil || tb.mem.Chain().Tracker() == nil || tb.mem.Chain().WalletInterface() == nil {
			return nil, errors.New("borgGroup bindHall requires active chain tracker and BRC-100 wallet")
		}
		if _, err := tb.mem.Groups().BindBorgHall(in.GroupID, bstack.BorgHallBinding{
			Hall:       hall,
			OrgPubHex:  orgPub,
			Hosts:      hosts,
			Headers:    tb.mem.Chain().Tracker(),
			Wallet:     tb.mem.Chain().WalletInterface(),
			HTTPClient: tb.httpClient,
		}); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "groupId": in.GroupID, "hall": hall, "orgPubHex": orgPub, "hosts": hosts}, nil
	case "exportEpoch":
		if tb.mem.Chain() == nil || tb.mem.Chain().WalletInterface() == nil {
			return nil, errors.New("borgGroup exportEpoch requires active BRC-100 wallet")
		}
		_, orgBytes, err := core.ParseStrictCompressedPubKey(tb.mem.Chain().IdentityPubHex())
		if err != nil {
			return nil, err
		}
		var recipKey [32]byte
		hx := strings.TrimSpace(in.RecipientEpochKeyHex)
		if hx == "" {
			return nil, errors.New("recipientEpochKeyHex is required (64 hex chars / 32 bytes; refusing to self-wrap epoch key)")
		}
		raw, dErr := hex.DecodeString(hx)
		if dErr != nil || len(raw) != 32 {
			return nil, errors.New("recipientEpochKeyHex must be 64 hex chars (32 bytes)")
		}
		copy(recipKey[:], raw)
		defer core.Zero32Array(&recipKey)
		rec, err := tb.mem.Groups().ExportEpochBsecret(ctx, tb.mem.Chain().WalletInterface(), orgBytes, in.GroupID, in.Epoch, recipKey)
		if err != nil {
			return nil, err
		}
		enc, err := rec.Encode()
		if err != nil {
			return nil, err
		}
		return map[string]any{"groupId": in.GroupID, "epoch": rec.Epoch, "bsecretRecordCborHex": hex.EncodeToString(enc)}, nil
	case "importEpoch":
		rawRec, err := hex.DecodeString(strings.TrimSpace(in.BsecretRecordCBORHex))
		if err != nil || len(rawRec) == 0 {
			return nil, errors.New("bsecretRecordCborHex is required for importEpoch")
		}
		rec, err := bstack.DecodeBsecretRecord(rawRec)
		if err != nil {
			return nil, err
		}
		rawKey, err := hex.DecodeString(strings.TrimSpace(in.RecipientEpochKeyHex))
		if err != nil || len(rawKey) != 32 {
			return nil, errors.New("recipientEpochKeyHex (32-byte hex) is required for importEpoch")
		}
		var memberEpochKey [32]byte
		copy(memberEpochKey[:], rawKey)
		memberPub := strings.TrimSpace(in.PubHex)
		if memberPub == "" && tb.mem.Chain() != nil {
			memberPub = tb.mem.Chain().IdentityPubHex()
		}
		if err := tb.mem.Groups().ImportEpochBsecret(in.GroupID, in.Name, memberPub, in.Role, rec, memberEpochKey); err != nil {
			return nil, err
		}
		g, _ := tb.mem.Groups().GetGroup(in.GroupID)
		return g, nil
	case "create":
		owner := in.PubHex
		if owner == "" {
			owner = tb.mem.Chain().IdentityPubHex()
		}
		return tb.mem.Groups().CreateGroup(in.GroupID, in.Name, owner)
	case "add":
		if dec, err := tb.mem.AuthorizeAction(princ, "rotate", policy.Resource{Type: "Fragment", ID: "group:" + in.GroupID, Shard: in.GroupID, Level: 0}); err != nil || !dec.Allow {
			return nil, fmt.Errorf("policy denied rotate on group %q", in.GroupID)
		}
		if err := tb.mem.Groups().AddMember(in.GroupID, in.PubHex, in.Role); err != nil {
			return nil, err
		}
		g, _ := tb.mem.Groups().GetGroup(in.GroupID)
		return g, nil
	case "revoke":
		if dec, err := tb.mem.AuthorizeAction(princ, "revoke", policy.Resource{Type: "Fragment", ID: "group:" + in.GroupID, Shard: in.GroupID, Level: 0}); err != nil || !dec.Allow {
			return nil, fmt.Errorf("policy denied revoke on group %q", in.GroupID)
		}
		ep, err := tb.mem.Groups().RevokeMember(in.GroupID, in.PubHex)
		if err != nil {
			return nil, err
		}
		return map[string]any{"groupId": in.GroupID, "revoked": in.PubHex, "newEpoch": ep}, nil
	default:
		g, ok := tb.mem.Groups().GetGroup(in.GroupID)
		if !ok {
			return nil, fmt.Errorf("unknown group %q", in.GroupID)
		}
		return g, nil
	}
}

// ExecProvisionClearance issues a scoped, expiring GGM KeyRing (and public GGM Manifest) for a shard,
// optionally setting the shard's ontological domain hierarchy and/or sealing the KeyRing via BRC-169/BRC-78.
func (tb *Toolbox) ExecProvisionClearance(ctx context.Context, in ProvisionClearanceInput) (map[string]any, error) {
	cc := CallerContextFor(ctx, policy.Principal{})
	if cc.FromHTTP && !cc.IsOperator {
		return nil, errors.New("operator token required for provisionClearance")
	}
	shard := strings.TrimSpace(in.Shard)
	if shard == "" {
		shard = "default"
	}
	if err := judge.ValidateShardName(shard, false); err != nil {
		return nil, err
	}
	if len(in.DomainEdges) > 0 {
		if err := tb.mem.Lattice().SetDomainHierarchy(shard, in.DomainEdges); err != nil {
			return nil, err
		}
	}
	if tb.mem == nil || tb.mem.Chain() == nil {
		return nil, errors.New("chain port required to sign KeyRing")
	}
	curEpoch := tb.mem.Lattice().CurrentEpoch(shard)
	if curEpoch == 0 {
		curEpoch = 1
	}
	tiers := make([]int, 0, in.MaxLevel+1)
	for lvl := 0; lvl <= in.MaxLevel && lvl < 80; lvl++ {
		tiers = append(tiers, lvl)
	}
	nowUnix := time.Now().Unix()
	signer := func(digest32 []byte) (string, string, error) {
		sig, sErr := tb.mem.Chain().SignDigest(ctx, digest32)
		if sErr != nil {
			return "", "", sErr
		}
		pubHex, pErr := tb.mem.Chain().SigningPubKeyHex(ctx)
		if pErr != nil {
			return "", "", pErr
		}
		return hex.EncodeToString(sig), pubHex, nil
	}
	kr, err := tb.mem.Lattice().IssueKeyRing(ctx, lattice.KeyRingRequest{
		PrincipalPubHex: strings.TrimSpace(in.RecipientPubHex),
		IssuedAt:        nowUnix,
		ExpiresAt:       nowUnix + 24*3600,
		Grants: []lattice.KeyRingGrantRequest{{
			Shard:          shard,
			MinEpoch:       curEpoch,
			MaxEpoch:       curEpoch,
			AllowedTiers:   tiers,
			AllowedDomains: in.Domains,
		}},
	}, signer)
	if err != nil {
		return nil, err
	}
	man, err := tb.mem.Lattice().BuildManifestGGM(ctx, shard, curEpoch)
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"shard":         shard,
		"epoch":         curEpoch,
		"clearanceRoot": kr.ClearanceRoot,
		"manifest":      man,
	}
	if recPub := strings.TrimSpace(in.RecipientPubHex); recPub != "" {
		if tb.mem.Chain().WalletInterface() == nil {
			return nil, errors.New("BRC-100 wallet required to seal KeyRing envelope")
		}
		sealed, sErr := lattice.SealKeyRingForRecipient(
			ctx,
			tb.mem.Chain().WalletInterface(),
			tb.mem.Chain().IdentityPubHex(),
			recPub,
			kr,
		)
		if sErr != nil {
			return nil, sErr
		}
		out["sealedKeyRing"] = sealed
	} else {
		out["keyRing"] = kr
	}
	return out, nil
}

// ExecRotateLattice bumps a shard's CLKA encryption epoch for forward secrecy.
func (tb *Toolbox) ExecRotateLattice(ctx context.Context, in RotateLatticeInput) (map[string]any, error) {
	cc := CallerContextFor(ctx, policy.Principal{})
	if cc.FromHTTP && !cc.IsOperator {
		return nil, errors.New("operator token required for rotateLattice")
	}
	shard := strings.TrimSpace(in.Shard)
	if shard == "" {
		shard = "default"
	}
	if err := judge.ValidateShardName(shard, false); err != nil {
		return nil, err
	}
	ep, err := tb.mem.Lattice().RotateEpoch(shard)
	if err != nil {
		return nil, err
	}
	return map[string]any{"shard": shard, "epoch": ep}, nil
}
