package server

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/kryptokrates/nektar-core/contracts"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/policy"
)

// --- Extended Operator MCP Input Structs (`network`, `node`, `security`) ---

type MCPNetworkInput struct {
	Action  string `json:"action" jsonschema:"peers|joinHub|leaveHub|handleClaim|handleShow|handleResolve"`
	Hub     string `json:"hub,omitempty" jsonschema:"Hub domain or origin URL"`
	Handle  string `json:"handle,omitempty" jsonschema:"Handle name or <name>@<domain>"`
	Domain  string `json:"domain,omitempty" jsonschema:"Handle domain"`
	Refresh bool   `json:"refresh,omitempty" jsonschema:"Force refresh"`
}

type MCPNodeInput struct {
	Action          string `json:"action,omitempty" jsonschema:"status|fund|doctor|approvals"`
	Faucet          bool   `json:"faucet,omitempty" jsonschema:"Testnet faucet drip"`
	Sync            bool   `json:"sync,omitempty" jsonschema:"Sync wallet UTXOs"`
	Mainnet         bool   `json:"mainnet,omitempty" jsonschema:"Mainnet pre-flight"`
	Hub             bool   `json:"hub,omitempty" jsonschema:"Hub diagnostics"`
	Network         string `json:"network,omitempty" jsonschema:"main|test|regtest"`
	MaxPerDaySats   uint64 `json:"maxPerDaySats,omitempty" jsonschema:"Daily cap sats"`
	MaxFeePerTxSats uint64 `json:"maxFeePerTxSats,omitempty" jsonschema:"Max fee sats"`
	ApprovalID      string `json:"approvalId,omitempty" jsonschema:"Approval ID"`
	Approve         bool   `json:"approve,omitempty" jsonschema:"Approve or deny"`
	SetKillSwitch   *bool  `json:"setKillSwitch,omitempty" jsonschema:"Toggle KILL switch"`
	UICapToken      string `json:"uiCapToken,omitempty" jsonschema:"UI capability token"`
}

type MCPSecurityInput struct {
	Action         string                  `json:"action" jsonschema:"borg|clearance|rotateLattice|authorize|rotateKey|revokeKey"`
	Op             string                  `json:"op,omitempty" jsonschema:"Borg op: create|add|revoke|get|bindHall|exportEpoch|importEpoch"`
	GroupID        string                  `json:"groupId,omitempty" jsonschema:"Borg group ID"`
	Memory         string                  `json:"memory,omitempty" jsonschema:"Target Law Book shard for clearance/rotateLattice/authorize/rotateKey"`
	PubHex         string                  `json:"pubHex,omitempty" jsonschema:"Member, recipient, new owner, or revoked compressed secp256k1 pubkey hex"`
	GenesisPubHex  string                  `json:"genesisPubHex,omitempty" jsonschema:"Genesis pubkey hex for dual-signed RotationCert"`
	RotationCert   *contracts.RotationCert `json:"rotationCert,omitempty" jsonschema:"Dual-signed §19 RotationCert to append to __identity__"`
	Reason         string                  `json:"reason,omitempty" jsonschema:"Revocation reason for action=revokeKey"`
	AutoAnchor     bool                    `json:"autoAnchor,omitempty" jsonschema:"Anchor __identity__/__revocations__ immediately"`
	MaxLevel       int                     `json:"maxLevel,omitempty" jsonschema:"Max clearance level"`
	Domains        []string                `json:"domains,omitempty" jsonschema:"Clearance domains"`
	PrincipalID    string                  `json:"principalId,omitempty" jsonschema:"Principal ID for PolicyDAG dry-run authorize"`
	PrincipalLevel int64                   `json:"principalLevel,omitempty" jsonschema:"Principal clearance level for authorize"`
	AuthAction     string                  `json:"authAction,omitempty" jsonschema:"PolicyDAG action name for authorize"`
	ResourceID     string                  `json:"resourceId,omitempty" jsonschema:"PolicyDAG resource ID for authorize"`
}

func (tb *Toolbox) ExecNetworkMECE(ctx context.Context, in MCPNetworkInput) (any, error) {
	action := strings.ToLower(strings.TrimSpace(in.Action))
	switch action {
	case "", "peers":
		return tb.ExecPeersWithInput(ctx, PeersToolInput{Refresh: in.Refresh})
	case "joinhub":
		return tb.ExecPeersWithInput(ctx, PeersToolInput{JoinHub: in.Hub})
	case "leavehub":
		return tb.ExecPeersWithInput(ctx, PeersToolInput{LeaveHub: in.Hub})
	case "handleclaim":
		return tb.ExecHandle(ctx, HandleToolInput{Action: "claim", Handle: in.Handle, Domain: in.Domain})
	case "handleshow":
		return tb.ExecHandle(ctx, HandleToolInput{Action: "show", Handle: in.Handle, Domain: in.Domain})
	case "handleresolve":
		return tb.ExecHandle(ctx, HandleToolInput{Action: "resolve", Handle: in.Handle, Domain: in.Domain})
	default:
		return nil, fmt.Errorf("network: unknown action %q", in.Action)
	}
}

func (tb *Toolbox) ExecNodeMECE(ctx context.Context, in MCPNodeInput) (any, error) {
	action := strings.ToLower(strings.TrimSpace(in.Action))
	switch action {
	case "", "status":
		return tb.ExecWalletStatus(ctx), nil
	case "fund":
		return tb.ExecFund(ctx, FundToolInput{Faucet: in.Faucet, Sync: in.Sync})
	case "doctor":
		return tb.ExecDoctorWithInput(ctx, DoctorToolInput{Mainnet: in.Mainnet, Hub: in.Hub})
	case "approvals":
		return tb.ExecListApprovals(ctx)
	case "switchnetwork":
		return tb.ExecSwitchNetwork(ctx, SwitchNetworkInput{
			Network:    in.Network,
			UICapToken: in.UICapToken,
		})
	case "updatespendguard":
		return tb.ExecUpdateSpendGuard(ctx, UpdateSpendGuardInput{
			MaxPerDaySats:   in.MaxPerDaySats,
			MaxFeePerTxSats: in.MaxFeePerTxSats,
			UICapToken:      in.UICapToken,
		})
	case "decideapproval":
		return tb.ExecDecideApproval(ctx, DecideApprovalInput{
			ApprovalID:    in.ApprovalID,
			Approve:       in.Approve,
			SetKillSwitch: in.SetKillSwitch,
			UICapToken:    in.UICapToken,
		})
	default:
		return nil, fmt.Errorf("node: unknown action %q (want status|fund|doctor|approvals)", in.Action)
	}
}

func (tb *Toolbox) ExecSecurityMECE(ctx context.Context, in MCPSecurityInput) (any, error) {
	action := strings.ToLower(strings.TrimSpace(in.Action))
	switch action {
	case "borg":
		return tb.ExecBorgGroupCtx(ctx, BorgGroupInput{
			Op:      in.Op,
			GroupID: in.GroupID,
			PubHex:  in.PubHex,
		})
	case "clearance":
		return tb.ExecProvisionClearance(ctx, ProvisionClearanceInput{
			Shard:           in.Memory,
			MaxLevel:        in.MaxLevel,
			Domains:         in.Domains,
			RecipientPubHex: in.PubHex,
		})
	case "rotatelattice":
		return tb.ExecRotateLattice(ctx, RotateLatticeInput{Shard: in.Memory})
	case "authorize":
		return tb.ExecAuthorize(ctx, AuthorizeToolInput{
			Principal: policy.Principal{Type: "Agent", ID: firstNonEmpty(in.PrincipalID, "agent"), Level: in.PrincipalLevel},
			Action:    in.AuthAction,
			Resource:  policy.Resource{Type: "Fragment", ID: in.ResourceID, Shard: in.Memory},
		})
	case "rotatekey":
		return tb.execSecurityRotateKey(ctx, in)
	case "revokekey":
		return tb.execSecurityRevokeKey(ctx, in)
	default:
		return nil, fmt.Errorf("security: unknown action %q (want borg|clearance|rotateLattice|authorize|rotateKey|revokeKey)", in.Action)
	}
}

func (tb *Toolbox) execSecurityRotateKey(ctx context.Context, in MCPSecurityInput) (any, error) {
	if cc := CallerContextFor(ctx, policy.Principal{}); cc.FromHTTP && !cc.IsOperator {
		return nil, errors.New("operator token required for rotateKey")
	}
	out := map[string]any{}
	if in.RotationCert != nil {
		genPub := strings.TrimSpace(in.GenesisPubHex)
		if genPub == "" {
			genPub = in.RotationCert.PrevPubHex
		}
		batch, err := tb.mem.AppendRotationCert(ctx, genPub, *in.RotationCert, in.AutoAnchor)
		if err != nil {
			return nil, err
		}
		out["epoch"] = in.RotationCert.Epoch
		out["newPubHex"] = in.RotationCert.NewPubHex
		out["revocationSmtRoot"] = tb.mem.RevocationSMTRoot()
		if batch != nil {
			out["identityAnchorTxid"] = batch.TxID
		}
	}
	if strings.TrimSpace(in.Memory) != "" && strings.TrimSpace(in.PubHex) != "" {
		rotBatch, err := tb.mem.RotateShardOwner(ctx, strings.TrimSpace(in.Memory), strings.TrimSpace(in.PubHex))
		if err != nil {
			return nil, err
		}
		out["memory"] = in.Memory
		out["rotateTxid"] = rotBatch.TxID
	}
	if len(out) == 0 {
		return nil, errors.New("security rotateKey requires rotationCert or (memory + pubHex)")
	}
	return out, nil
}

func (tb *Toolbox) execSecurityRevokeKey(ctx context.Context, in MCPSecurityInput) (any, error) {
	if cc := CallerContextFor(ctx, policy.Principal{}); cc.FromHTTP && !cc.IsOperator {
		return nil, errors.New("operator token required for revokeKey")
	}
	smtRoot, err := tb.mem.RevokeKey(ctx, in.PubHex, firstNonEmpty(strings.TrimSpace(in.Reason), "operator-revocation"))
	if err != nil {
		return nil, err
	}
	out := map[string]any{"keyId": strings.ToLower(strings.TrimSpace(in.PubHex)), "revocationSmtRoot": smtRoot}
	if in.AutoAnchor {
		if batch, aErr := tb.mem.AnchorShard(ctx, memory.RevocationsShard); aErr == nil && batch != nil {
			out["anchorTxid"] = batch.TxID
		}
	}
	return out, nil
}
