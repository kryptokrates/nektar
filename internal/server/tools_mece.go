package server

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/kryptokrates/nektar-core/contracts"
	nwallet "github.com/kryptokrates/nektar-core/wallet"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/policy"
)

// --- Extended Operator MCP Input Structs (`network`, `node`, `security`) ---

type MCPNetworkInput struct {
	Action  string `json:"action" jsonschema:"peers|hubs|probeHub|joinHub|leaveHub|handleClaim|handleShow|handleResolve"`
	Hub     string `json:"hub,omitempty" jsonschema:"Hub domain or origin URL"`
	Handle  string `json:"handle,omitempty" jsonschema:"Handle name or <name>@<domain>"`
	Domain  string `json:"domain,omitempty" jsonschema:"Handle domain"`
	Refresh bool   `json:"refresh,omitempty" jsonschema:"Force refresh"`
}

type MCPNodeInput struct {
	Action            string              `json:"action,omitempty" jsonschema:"status|wallet|handle|connections|connectWallet|topup|withdraw|contextKey|fund|sync|utxos|baskets|actions|ledger|payments|lowAlert|import|send|sweep|consolidate|fuel|doctor|approvals|switchNetwork|updateSpendGuard|decideApproval"`
	Handle            string              `json:"handle,omitempty" jsonschema:"bfinger handle (<name> or <name>@nektar.run) for action=handle"`
	HandleAction      string              `json:"handleAction,omitempty" jsonschema:"show|claim|resolve for action=handle"`
	Domain            string              `json:"domain,omitempty" jsonschema:"Handle domain (default nektar.run)"`
	WalletURL         string              `json:"walletUrl,omitempty" jsonschema:"External BRC-100 wallet URL (desktop / json+http://127.0.0.1:3321 / wirewallet / auth+https://)"`
	Disconnect        bool                `json:"disconnect,omitempty" jsonschema:"Disconnect linked external BRC-100 wallet"`
	Probe             bool                `json:"probe,omitempty" jsonschema:"Probe local BSV Desktop (:3321) and bheaderd (:8090)"`
	Space             string              `json:"space,omitempty" jsonschema:"Space name for unlinkable bcommon/contextkey derivation"`
	Faucet            bool                `json:"faucet,omitempty" jsonschema:"Testnet faucet drip"`
	Sync              bool                `json:"sync,omitempty" jsonschema:"Sync wallet UTXOs"`
	HubURL            string              `json:"hubUrl,omitempty" jsonschema:"Optional Hub URL for faucet"`
	Mainnet           bool                `json:"mainnet,omitempty" jsonschema:"Mainnet pre-flight"`
	Hub               bool                `json:"hub,omitempty" jsonschema:"Hub diagnostics"`
	Network           string              `json:"network,omitempty" jsonschema:"main|test|regtest"`
	Basket            string              `json:"basket,omitempty" jsonschema:"Basket filter for utxos (all|default|reserve|fuel)"`
	Limit             int                 `json:"limit,omitempty" jsonschema:"Pagination limit for utxos|actions|ledger|payments"`
	Direction         string              `json:"direction,omitempty" jsonschema:"Ledger direction filter (all|in|out|self)"`
	SinceUnix         int64               `json:"sinceUnix,omitempty" jsonschema:"Ledger start unix timestamp"`
	UntilUnix         int64               `json:"untilUnix,omitempty" jsonschema:"Ledger end unix timestamp"`
	FiatRateUSD       float64             `json:"fiatRateUsd,omitempty" jsonschema:"Optional BSV/USD spot rate for ledger"`
	To                string              `json:"to,omitempty" jsonschema:"Destination P2PKH address, <handle>@domain, or 66-hex BRC-100 pubkey"`
	Sats              uint64              `json:"sats,omitempty" jsonschema:"Amount in satoshis (for send, fuel, or lowAlert)"`
	Description       string              `json:"description,omitempty" jsonschema:"Transaction description"`
	TxID              string              `json:"txid,omitempty" jsonschema:"Mined 64-hex txid to import"`
	ImportTxID        string              `json:"importTxid,omitempty" jsonschema:"Alias for txid"`
	BEEFHex           string              `json:"beefHex,omitempty" jsonschema:"AtomicBEEF / BEEF hex to import"`
	ImportBEEF        string              `json:"importBeef,omitempty" jsonschema:"Alias for beefHex"`
	OutputIndex       uint32              `json:"outputIndex,omitempty" jsonschema:"BRC-29 output index"`
	DerivationPrefix  string              `json:"derivationPrefix,omitempty" jsonschema:"BRC-29 base64 derivation prefix"`
	DerivationSuffix  string              `json:"derivationSuffix,omitempty" jsonschema:"BRC-29 base64 derivation suffix"`
	SenderIdentityKey string              `json:"senderIdentityKey,omitempty" jsonschema:"BRC-29 66-hex sender identity pubkey"`
	PaymentPacket     *BRC29PaymentPacket `json:"paymentPacket,omitempty" jsonschema:"nektar-brc29-payment/v1 JSON packet"`
	DryRun            bool                `json:"dryRun,omitempty" jsonschema:"Preview sweep fees and chunks without broadcasting"`
	IncludeCarriers   bool                `json:"includeCarriers,omitempty" jsonschema:"Sweep >20-sat carrier slots"`
	RevokeCarriers    bool                `json:"revokeCarriers,omitempty" jsonschema:"Sweep 1-sat carrier slots"`
	BelowSats         uint64              `json:"belowSats,omitempty" jsonschema:"Merge UTXOs below this satoshi threshold"`
	MaxInputs         int                 `json:"maxInputs,omitempty" jsonschema:"Max inputs per consolidate/sweep tx"`
	Target            int                 `json:"target,omitempty" jsonschema:"Target fuel UTXO count"`
	MaxPerDaySats     uint64              `json:"maxPerDaySats,omitempty" jsonschema:"Daily cap sats"`
	MaxFeePerTxSats   uint64              `json:"maxFeePerTxSats,omitempty" jsonschema:"Max fee sats"`
	ApprovalID        string              `json:"approvalId,omitempty" jsonschema:"Approval ID"`
	Approve           bool                `json:"approve,omitempty" jsonschema:"Approve or deny"`
	SetKillSwitch     *bool               `json:"setKillSwitch,omitempty" jsonschema:"Toggle KILL switch"`
}

type MCPSecurityInput struct {
	Action         string                  `json:"action" jsonschema:"borg|clearance|rotateLattice|authorize|rotateKey|revokeKey"`
	Op             string                  `json:"op,omitempty" jsonschema:"Borg op: create|add|revoke|get|bindHall|exportEpoch|importEpoch"`
	GroupID        string                  `json:"groupId,omitempty" jsonschema:"Borg group ID"`
	Space          string                  `json:"space,omitempty" jsonschema:"Target Space name for clearance/rotateLattice/authorize/rotateKey"`
	Memory         string                  `json:"memory,omitempty" jsonschema:"Alias for space"`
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
	case "", "peers", "hubs":
		return tb.ExecPeersWithInput(ctx, PeersToolInput{Refresh: in.Refresh})
	case "probehub", "canary":
		return tb.ExecPeersWithInput(ctx, PeersToolInput{Refresh: true})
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
	case "wallet":
		if err := tb.requireOperatorCallerAuth(ctx); err != nil {
			return nil, err
		}
		return tb.BuildWalletSnapshot(ctx, true), nil
	case "handle":
		if err := tb.requireOperatorCallerAuth(ctx); err != nil {
			return nil, err
		}
		return tb.ExecHandle(ctx, HandleToolInput{Action: in.HandleAction, Handle: in.Handle, Domain: in.Domain})
	case "connections":
		if in.Disconnect || strings.TrimSpace(in.WalletURL) != "" {
			return tb.ExecWalletConnect(ctx, in.WalletURL, in.Disconnect)
		}
		return tb.ExecWalletConnections(ctx, in.Probe)
	case "connectwallet":
		return tb.ExecWalletConnect(ctx, in.WalletURL, in.Disconnect)
	case "topup":
		return tb.ExecWalletTopUp(ctx, in.WalletURL, in.Sats, in.Description)
	case "withdraw":
		return tb.ExecWalletWithdraw(ctx, in.WalletURL, in.Sats, in.Description)
	case "contextkey":
		return tb.ExecWalletContextKey(ctx, in.Space)
	case "fund":
		return tb.ExecFund(ctx, FundToolInput{Faucet: in.Faucet, Sync: in.Sync, HubURL: in.HubURL, ImportTxID: firstNonEmpty(in.ImportTxID, in.TxID), ImportBEEF: firstNonEmpty(in.ImportBEEF, in.BEEFHex)})
	case "sync":
		return tb.ExecWalletSync(ctx)
	case "utxos":
		return tb.ExecWalletUTXOs(ctx, in.Basket, in.Limit)
	case "baskets":
		return tb.ExecWalletBaskets(ctx)
	case "actions":
		return tb.ExecWalletActions(ctx, in.Limit)
	case "ledger":
		return tb.ExecWalletLedger(ctx, nwallet.LedgerFilter{SinceUnix: in.SinceUnix, UntilUnix: in.UntilUnix, Direction: in.Direction, FiatRateUSD: in.FiatRateUSD, Limit: in.Limit})
	case "payments":
		return tb.ExecWalletPayments(ctx, in.Limit)
	case "lowalert":
		return tb.ExecWalletSetLowAlert(ctx, in.Sats)
	case "import", "internalize":
		return tb.ExecWalletImport(ctx, WalletImportInput{
			TxID: firstNonEmpty(in.TxID, in.ImportTxID), BEEFHex: firstNonEmpty(in.BEEFHex, in.ImportBEEF),
			OutputIndex: in.OutputIndex, DerivationPrefix: in.DerivationPrefix, DerivationSuffix: in.DerivationSuffix,
			SenderIdentityKey: in.SenderIdentityKey, Description: in.Description, Packet: in.PaymentPacket,
		})
	case "send":
		return tb.ExecWalletSend(ctx, WalletSendInput{To: in.To, Sats: in.Sats, Description: in.Description})
	case "sweep":
		return tb.ExecWalletSweep(ctx, WalletSweepInput{To: in.To, DryRun: in.DryRun, IncludeCarriers: in.IncludeCarriers, RevokeCarriers: in.RevokeCarriers, MaxPerTx: in.MaxInputs})
	case "consolidate":
		return tb.ExecWalletConsolidate(ctx, nwallet.ConsolidateArgs{BelowSats: in.BelowSats, MaxInputs: in.MaxInputs})
	case "fuel":
		return tb.ExecWalletFuel(ctx, in.Target, in.Sats)
	case "doctor":
		return tb.ExecDoctorWithInput(ctx, DoctorToolInput{Mainnet: in.Mainnet, Hub: in.Hub})
	case "approvals":
		return tb.ExecListApprovals(ctx)
	case "switchnetwork":
		return tb.ExecSwitchNetwork(ctx, SwitchNetworkInput{Network: in.Network})
	case "updatespendguard":
		return tb.ExecUpdateSpendGuard(ctx, UpdateSpendGuardInput{MaxPerDaySats: in.MaxPerDaySats, MaxFeePerTxSats: in.MaxFeePerTxSats})
	case "decideapproval":
		return tb.ExecDecideApproval(ctx, DecideApprovalInput{ApprovalID: in.ApprovalID, Approve: in.Approve, SetKillSwitch: in.SetKillSwitch})
	default:
		return nil, fmt.Errorf("node: unknown action %q", in.Action)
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
			Shard:           firstNonEmpty(in.Space, in.Memory),
			MaxLevel:        in.MaxLevel,
			Domains:         in.Domains,
			RecipientPubHex: in.PubHex,
		})
	case "rotatelattice":
		return tb.ExecRotateLattice(ctx, RotateLatticeInput{Shard: firstNonEmpty(in.Space, in.Memory)})
	case "authorize":
		return tb.ExecAuthorize(ctx, AuthorizeToolInput{
			Principal: policy.Principal{Type: "Agent", ID: firstNonEmpty(in.PrincipalID, "agent"), Level: in.PrincipalLevel},
			Action:    in.AuthAction,
			Resource:  policy.Resource{Type: "Fragment", ID: in.ResourceID, Shard: firstNonEmpty(in.Space, in.Memory)},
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
	if sp := firstNonEmpty(in.Space, in.Memory); sp != "" && strings.TrimSpace(in.PubHex) != "" {
		rotBatch, err := tb.mem.RotateShardOwner(ctx, sp, strings.TrimSpace(in.PubHex))
		if err != nil {
			return nil, err
		}
		out["space"] = sp
		out["memory"] = sp
		out["rotateTxid"] = rotBatch.TxID
	}
	if len(out) == 0 {
		return nil, errors.New("security rotateKey requires rotationCert or (space + pubHex)")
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
		if batch, aErr := tb.mem.AnchorShard(ctx, judge.RevocationsShard); aErr == nil && batch != nil {
			out["anchorTxid"] = batch.TxID
		}
	}
	return out, nil
}
