package marketsvc

import (
	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/marketpolicy"
)

const (
	kvMarketStateV1    = "nektar_fragment_market_state_v1"
	kvMarketKeyRingsV1 = "nektar_fragment_market_keyrings_v1"
)

// MarketPreviewItem represents one human-readable entry in the "Shared vs. Kept Private" trust preview.
type MarketPreviewItem struct {
	Kind   string `json:"kind"`
	Label  string `json:"label"`
	Detail string `json:"detail,omitempty"`
}

// MarketListingRecord tracks a fragment bundle (`MemoryPacket`) or live epoch pass (`KeyRing`)
// published from this node or discovered across connected 1bsv Overlay Hubs.
type MarketListingRecord struct {
	OfferID          string                     `json:"offerId"`
	ProductKind      string                     `json:"productKind"`          // memory_packet | keyring_pass
	AccessTier       string                     `json:"accessTier,omitempty"` // public | context_e2e | vault_e2e
	Title            string                     `json:"title"`
	Summary          string                     `json:"summary,omitempty"`
	Space            string                     `json:"space"`
	Domains          []string                   `json:"domains"`
	Tags             []string                   `json:"tags,omitempty"`
	PriceSats        uint64                     `json:"priceSats"`
	Fragments        []bstack.ListedFragmentRef `json:"fragments"`
	Shared           []MarketPreviewItem        `json:"shared,omitempty"`
	KeptPrivate      []MarketPreviewItem        `json:"keptPrivate,omitempty"`
	SharedCount      int                        `json:"sharedCount"`
	KeptPrivateCount int                        `json:"keptPrivateCount"`
	MinEpoch         uint64                     `json:"minEpoch,omitempty"`
	MaxEpoch         uint64                     `json:"maxEpoch,omitempty"`
	ChirpURL         string                     `json:"chirpUrl,omitempty"`
	PacketBase64     string                     `json:"packetBase64,omitempty"`
	KeyRingJSON      string                     `json:"keyRingJson,omitempty"`
	BboxOffice          string                     `json:"bboxOffice,omitempty"`
	SellerEndpoint      string                     `json:"sellerEndpoint,omitempty"`
	OwnerVaultConfirmed bool                       `json:"ownerVaultConfirmed,omitempty"`
	SellerPubHex        string                     `json:"sellerPubHex"`
	SellerHandle     string                     `json:"sellerHandle,omitempty"`
	RecipientHandle  string                     `json:"recipientHandle,omitempty"`
	RecipientPubHex  string                     `json:"recipientPubHex,omitempty"`
	IsMine           bool                       `json:"isMine"`
	Purchased        bool                       `json:"purchased"`
	AdoptedSpace     string                     `json:"adoptedSpace,omitempty"`
	OriginVerified   bool                       `json:"originVerified,omitempty"`
	FundingTreeTxID  string                     `json:"fundingTreeTxid,omitempty"`
	FundingVout      uint32                     `json:"fundingVout,omitempty"`
	CarrierTxID      string                     `json:"carrierTxid,omitempty"`
	TargetHubs       []string                   `json:"targetHubs,omitempty"`
	ConfirmedHubs    []string                   `json:"confirmedHubs,omitempty"`
	MissingHubs      []string                   `json:"missingHubs,omitempty"`
	Hits             int                        `json:"hits"`
	SoldCount        int                        `json:"soldCount"`
	EarnedSats       uint64                     `json:"earnedSats"`
	Status           string                     `json:"status"` // active | retracted | expired
	CreatedAt        int64                      `json:"createdAt"`
	ExpiresAt        int64                      `json:"expiresAt"`
	RetractedAt      int64                      `json:"retractedAt,omitempty"`
}

// MarketBountyRecord tracks a demand-side Wanted Memory Bounty (`WantAd` + `bcommon/race` rank payout).
type MarketBountyRecord struct {
	WantID            string                     `json:"wantId"`
	Query             string                     `json:"query"`
	Domains           []string                   `json:"domains"`
	RewardSats        uint64                     `json:"rewardSats"`
	MaxRanks          int                        `json:"maxRanks"`
	RankPayouts       []uint64                   `json:"rankPayouts,omitempty"`
	DerivationPrefix  string                     `json:"derivationPrefix,omitempty"`
	PosterPubHex      string                     `json:"posterPubHex"`
	PosterHandle      string                     `json:"posterHandle,omitempty"`
	IsMine            bool                       `json:"isMine"`
	CommitmentHex     string                     `json:"commitmentHex,omitempty"`
	FundingTreeTxID   string                     `json:"fundingTreeTxid,omitempty"`
	FundingVout       uint32                     `json:"fundingVout,omitempty"`
	ConfirmedHubs     []string                   `json:"confirmedHubs,omitempty"`
	MatchedLocal      []bstack.ListedFragmentRef `json:"matchedLocal,omitempty"`
	Status            string                     `json:"status"` // open | fulfilled | reclaimed | retracted
	FulfilledByRef    string                     `json:"fulfilledByRef,omitempty"`
	FulfilledByHandle string                     `json:"fulfilledByHandle,omitempty"`
	FulfilledOfferID  string                     `json:"fulfilledOfferId,omitempty"`
	SettlementTxID    string                     `json:"settlementTxid,omitempty"`
	CreatedAt         int64                      `json:"createdAt"`
	ExpiresAt         int64                      `json:"expiresAt"`
}

// MarketLedgerEntry explains one money-flow or commercial lifecycle event in plain English ("Where the money went").
type MarketLedgerEntry struct {
	ID                 string   `json:"id"`
	AtUnix             int64    `json:"atUnix"`
	Direction          string   `json:"direction"` // in | out | self
	EventKind          string   `json:"eventKind"` // fragment_sale | fragment_buy | keyring_sale | keyring_buy | bounty_post | bounty_won | reclaimed | retract_sweep | free_drop
	Headline           string   `json:"headline"`
	Space              string   `json:"space,omitempty"`
	FragmentRefs       []string `json:"fragmentRefs,omitempty"`
	OfferID            string   `json:"offerId,omitempty"`
	WantID             string   `json:"wantId,omitempty"`
	CounterpartyHandle string   `json:"counterpartyHandle,omitempty"`
	CounterpartyPubHex string   `json:"counterpartyPubHex,omitempty"`
	HubURL             string   `json:"hubUrl,omitempty"`
	GrossSats          uint64   `json:"grossSats"`
	FeeSats            uint64   `json:"feeSats"`
	NetSats            uint64   `json:"netSats"`
	Status             string   `json:"status"` // settled | held | reclaimed | free
	TxID               string   `json:"txid,omitempty"`
	DerivationPrefix   string   `json:"derivationPrefix,omitempty"`
	DerivationSuffix   string   `json:"derivationSuffix,omitempty"`
	ExpiresAt          int64    `json:"expiresAt,omitempty"`
}

// LoomNode is a Left-column Fragment or Bounty capsule in "The Honey Loom" live SVG topology.
type LoomNode struct {
	ID         string `json:"id"`
	Ref        string `json:"ref"`
	Title      string `json:"title"`
	Kind       string `json:"kind"` // memory_packet | keyring_pass | bounty
	Space      string `json:"space,omitempty"`
	PriceSats  uint64 `json:"priceSats"`
	EarnedSats uint64 `json:"earnedSats"`
	Status     string `json:"status"`
}

// LoomHubNode is a Center-column 1bsv Overlay Hub replica node in "The Honey Loom".
type LoomHubNode struct {
	ID           string `json:"id"`
	URL          string `json:"url"`
	Label        string `json:"label"`
	Reachable    bool   `json:"reachable"`
	LatencyMs    int64  `json:"latencyMs"`
	AllAgree     bool   `json:"allAgree"`
	ReplicaCount int    `json:"replicaCount"`
}

// LoomPeerNode is a Right-column `@handle@nektar.run` counterparty node in "The Honey Loom".
type LoomPeerNode struct {
	ID        string `json:"id"`
	Handle    string `json:"handle"`
	PubHex    string `json:"pubHex,omitempty"`
	Role      string `json:"role"` // buyer | seller | hunter | self
	TotalSats uint64 `json:"totalSats"`
}

// LoomThread connects `Fragment <-> Hub` or `Hub <-> Counterparty` in "The Honey Loom".
type LoomThread struct {
	From   string `json:"from"`
	ViaHub string `json:"viaHub"`
	To     string `json:"to,omitempty"`
	Kind   string `json:"kind"` // replica | sale | buy | bounty
	Sats   uint64 `json:"sats,omitempty"`
	Agreed bool   `json:"agreed"`
	Active bool   `json:"active"`
}

// HoneyLoomGraph holds the live 3-column topology rendered at the top of the Market tab.
type HoneyLoomGraph struct {
	Fragments []LoomNode     `json:"fragments"`
	Hubs      []LoomHubNode  `json:"hubs"`
	Peers     []LoomPeerNode `json:"peers"`
	Threads   []LoomThread   `json:"threads"`
}

// MarketMetrics summarizes the 3 quiet numbers at the top of the Market tab.
type MarketMetrics struct {
	EarnedSats       uint64 `json:"earnedSats"`
	SpentSats        uint64 `json:"spentSats"`
	FeesSats         uint64 `json:"feesSats"`
	ActiveListings   int    `json:"activeListings"`
	ActiveHubs       int    `json:"activeHubs"`
	OpenBounties     int    `json:"openBounties"`
	MatchedBounties  int    `json:"matchedBounties"`
	AllHubsAgree     bool   `json:"allHubsAgree"`
	SelfHandle       string `json:"selfHandle,omitempty"`
	SelfIdentityPub  string `json:"selfIdentityPub,omitempty"`
	BalanceSats      uint64 `json:"balanceSats"`
}

// OverviewResponse is the single lightweight payload powering the Market tab and `nektar market`.
type OverviewResponse struct {
	OK               bool                                     `json:"ok"`
	Policy           *marketpolicy.SignedMarketPolicyEnvelope `json:"policy,omitempty"`
	Presets          []marketpolicy.PresetDescriptor          `json:"presets,omitempty"`
	Metrics          MarketMetrics                            `json:"metrics"`
	Loom             HoneyLoomGraph                           `json:"loom"`
	Published        []MarketListingRecord                    `json:"published"`
	Discover         []MarketListingRecord                    `json:"discover"`
	Purchased        []MarketListingRecord                    `json:"purchased"`
	Bounties         []MarketBountyRecord                     `json:"bounties"`
	SuggestedGaps    []string                                 `json:"suggestedGaps,omitempty"`
	HubHealth        []bstack.HubReplicaHealth                `json:"hubHealth"`
	History          []MarketLedgerEntry                      `json:"history"`
	LocalPublishable []bstack.ListedFragmentRef               `json:"localPublishable,omitempty"`
}

type persistedMarketState struct {
	Listings  []MarketListingRecord `json:"listings"`
	Purchased []MarketListingRecord `json:"purchased"`
	Bounties  []MarketBountyRecord  `json:"bounties"`
	History   []MarketLedgerEntry   `json:"history"`
}

// PublishInput requests a dry-run Shared-vs-Private preview or live Hub publication of exact fragments or an epoch KeyRing.
type PublishInput struct {
	Space                  string   `json:"space"`
	Seq                    int64    `json:"seq,omitempty"`
	Seqs                   []int64  `json:"seqs,omitempty"`
	ProductKind            string   `json:"productKind,omitempty"` // memory_packet (default) | keyring_pass
	AccessLevel            int      `json:"accessLevel,omitempty"` // 0=Public, 25=Context (E2E), 80=Vault (Owner E2E)
	VaultKind              string   `json:"vaultKind,omitempty"`   // lock | door
	EpistemicBasis         string   `json:"epistemicBasis,omitempty"`
	IncludeLineage         *bool    `json:"includeLineage,omitempty"`
	Title                  string   `json:"title,omitempty"`
	Domains                []string `json:"domains,omitempty"`
	Tags                   []string `json:"tags,omitempty"`
	PriceSats              uint64   `json:"priceSats"`
	UseDefaultPrice        bool     `json:"useDefaultPrice,omitempty"`
	MinEpoch               uint64   `json:"minEpoch,omitempty"`
	MaxEpoch               uint64   `json:"maxEpoch,omitempty"`
	Hubs                   []string `json:"hubs,omitempty"`
	TTLHours               int      `json:"ttlHours,omitempty"`
	RecipientHandle        string   `json:"recipientHandle,omitempty"`
	OwnerVaultConfirmed    bool     `json:"ownerVaultConfirmed,omitempty"`
	HumanOverrideConfirmed bool     `json:"humanOverrideConfirmed,omitempty"`
	DryRun                 bool     `json:"dryRun,omitempty"`
	IsAgentCaller          bool     `json:"-"`
	CallerIsOperator       bool     `json:"-"`
	callerAuthKnown        bool
}

// BuyInput purchases (or claims at 0 sats) a Market listing and auto-adopts its verified MemoryPacket or KeyRing.
type BuyInput struct {
	OfferID                string `json:"offerId"`
	HubURL                 string `json:"hubUrl,omitempty"`
	SellerURL              string `json:"sellerUrl,omitempty"`
	TargetSpace            string `json:"targetSpace,omitempty"`
	MaxPriceSats           uint64 `json:"maxPriceSats,omitempty"`
	HumanOverrideConfirmed bool   `json:"humanOverrideConfirmed,omitempty"`
	IsAgentCaller          bool   `json:"-"`
	CallerIsOperator       bool   `json:"-"`
	callerAuthKnown        bool
	CallerLabel            string `json:"-"`
}

// MarketBRC29Payment carries a buyer's unbroadcast or confirmed BRC-29 AtomicBEEF payment proof
// for BRC-105 payment-gated seller fulfillment (`POST /v1/market/fulfill`).
type MarketBRC29Payment struct {
	DerivationPrefix  string `json:"derivationPrefix"`
	DerivationSuffix  string `json:"derivationSuffix"`
	SenderIdentityKey string `json:"senderIdentityKey,omitempty"`
	Transaction       string `json:"transaction"` // base64 AtomicBEEF
}

// FulfillRequest requests post-payment E2E artifact delivery from a seller node.
type FulfillRequest struct {
	OfferID     string              `json:"offerId"`
	BuyerPubHex string              `json:"buyerPubHex,omitempty"`
	BuyerHandle string              `json:"buyerHandle,omitempty"`
	Payment     *MarketBRC29Payment `json:"payment,omitempty"`
}

// FulfillResponse carries the seller's cryptographically bound, E2E-sealed deliverable after payment verification.
type FulfillResponse struct {
	OK                bool   `json:"ok"`
	OfferID           string `json:"offerId"`
	ProductKind       string `json:"productKind"`
	AccessTier        string `json:"accessTier"`
	SellerPubHex      string `json:"sellerPubHex"`
	BuyerPubHex       string `json:"buyerPubHex,omitempty"`
	PaymentTxID       string `json:"paymentTxid,omitempty"`
	PaidSats          uint64 `json:"paidSats,omitempty"`
	SealedEnvelopeB64 string `json:"sealedEnvelopeB64,omitempty"`
	PacketBase64      string `json:"packetBase64,omitempty"`
	KeyRingJSON       string `json:"keyRingJson,omitempty"`
}

// PurchasedKeyRingRecord stores a cryptographically verified Public-only KeyRing acquired via the Market.
type PurchasedKeyRingRecord struct {
	OfferID      string `json:"offerId"`
	Space        string `json:"space"`
	TargetSpace  string `json:"targetSpace"`
	SellerPubHex string `json:"sellerPubHex"`
	MinEpoch     uint64 `json:"minEpoch"`
	MaxEpoch     uint64 `json:"maxEpoch"`
	KeyRingJSON  string `json:"keyRingJson"`
	AdoptedAt    int64  `json:"adoptedAt"`
}

// BountyInput posts or fulfills a demand-side Wanted Memory Bounty (`WantAd` + `bcommon/race`).
type BountyInput struct {
	Op                     string   `json:"op"` // post | fulfill
	WantID                 string   `json:"wantId,omitempty"`
	Query                  string   `json:"query,omitempty"`
	Domains                []string `json:"domains,omitempty"`
	Sats                   uint64   `json:"sats,omitempty"`
	MaxRanks               int      `json:"maxRanks,omitempty"`
	Space                  string   `json:"space,omitempty"`
	Seq                    int64    `json:"seq,omitempty"`
	TTLHours               int      `json:"ttlHours,omitempty"`
	HumanOverrideConfirmed bool     `json:"humanOverrideConfirmed,omitempty"`
	IsAgentCaller          bool     `json:"-"`
	CallerLabel            string   `json:"-"`
}

// ReclaimInput reclaims an expired unfulfilled order or bounty back to the local wallet pool.
type ReclaimInput struct {
	ID string `json:"id"` // OfferID, WantID, or Ledger Entry ID
}

// HistoryFilter filters "Where the money went" commercial history rows.
type HistoryFilter struct {
	Direction   string `json:"direction,omitempty"` // all | in | out | self
	Space       string `json:"space,omitempty"`
	FragmentRef string `json:"fragmentRef,omitempty"`
	HubURL      string `json:"hubUrl,omitempty"`
	Handle      string `json:"handle,omitempty"`
	Limit       int    `json:"limit,omitempty"`
}
