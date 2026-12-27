package marketsvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/marketpolicy"
	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar-core/sysutil"
	nwallet "github.com/kryptokrates/nektar-core/wallet"
)

// Buy executes an atomic 1bsv purchase (or 0-sat claim), enforcing Step-0 MarketPolicy,
// auto-adopting into `market/<seller>` quarantine by default, and recording exact money-flow provenance.
func (e *Engine) Buy(ctx context.Context, in BuyInput) (map[string]any, error) {
	id := strings.TrimSpace(in.OfferID)
	if id == "" {
		return nil, errors.New("market buy: offerId is required")
	}
	target, err := e.resolveOfferForBuy(ctx, id, in.HubURL)
	if err != nil {
		return nil, err
	}
	if in.MaxPriceSats > 0 && target.PriceSats > in.MaxPriceSats {
		return nil, fmt.Errorf("market buy: listing price %d sats exceeds maxPriceSats %d", target.PriceSats, in.MaxPriceSats)
	}
	actor := "human"
	if in.IsAgentCaller {
		actor = "agent"
	}
	if in.HumanOverrideConfirmed && (in.IsAgentCaller || (in.callerAuthKnown && !in.CallerIsOperator)) {
		return nil, errors.New("market_operator_required: human policy override requires operator authentication")
	}
	freshness := e.checkPreBuyFreshness(ctx, target)
	polOut, err := e.enforcePolicyFirst(ctx, marketpolicy.ActionRequest{
		Actor:                  actor,
		Action:                 "buy",
		Space:                  strings.TrimSpace(in.TargetSpace),
		TargetSpace:            strings.TrimSpace(in.TargetSpace),
		Domains:                target.Domains,
		PriceSats:              target.PriceSats,
		OriginVerified:         target.OriginVerified,
		FreshnessStatus:        freshness,
		CounterpartyHandle:     target.SellerHandle,
		CounterpartyPubHex:     target.SellerPubHex,
		HubURLs:                target.ConfirmedHubs,
		HumanOverrideConfirmed: in.HumanOverrideConfirmed,
	}, "buy "+id)
	if err != nil {
		return nil, err
	}
	if target.Status == "retracted" {
		return nil, fmt.Errorf("market buy: listing %s has been retracted by seller", target.OfferID)
	}
	if target.ExpiresAt > 0 && target.ExpiresAt <= time.Now().Unix() {
		return nil, fmt.Errorf("market buy: listing %s has expired", target.OfferID)
	}

	targetSpace := firstNonEmpty(strings.TrimSpace(in.TargetSpace), polOut.ResolvedTargetSpace, target.Space, "adopted")
	var payRes *nwallet.SendResult
	if target.PriceSats > 0 {
		if e.mem == nil || e.mem.Chain() == nil {
			return nil, errors.New("market buy: wallet chain port required for paid purchase")
		}
		desc := fmt.Sprintf("Nektar Market: %s (%s)", summarizeFragmentRefs(target), target.OfferID)
		tx, fee, spend, builtRes, alreadyBroadcast, bErr := e.mem.Chain().BuildBRC29Tx(ctx, target.SellerPubHex, target.PriceSats, desc)
		if bErr != nil {
			return nil, fmt.Errorf("market buy payment build failed: %w", bErr)
		}
		txid := tx.TxID().String()
		if !alreadyBroadcast {
			if sgErr := e.mem.Chain().CheckAndRecordSpendGuard(txid, fee, spend); sgErr != nil {
				_ = e.mem.Chain().AbortNoSend(ctx, txid)
				return nil, fmt.Errorf("market buy SpendGuard blocked: %w", sgErr)
			}
		}
		payProof := buildMarketPaymentProof(builtRes, e.mem.Chain().IdentityPubHex())
		adopted, originOK, sellerCredited, deliverErr := e.fulfillAndAdoptPurchase(ctx, target, targetSpace, in.SellerURL, payProof)
		if deliverErr != nil || !adopted {
			if !alreadyBroadcast {
				_ = e.mem.Chain().AbortNoSend(ctx, txid)
				_ = e.mem.Chain().RefundSpendGuard(txid)
			}
			if deliverErr != nil {
				return nil, fmt.Errorf("market buy: delivery or quarantine validation failed for %s (zero satoshis broadcast): %w", target.OfferID, deliverErr)
			}
			return nil, fmt.Errorf("market buy: delivery or quarantine validation failed for %s (zero satoshis broadcast)", target.OfferID)
		}
		if !alreadyBroadcast {
			if _, brErr := e.mem.Chain().Broadcast(ctx, tx, fee, spend); brErr != nil {
				return nil, fmt.Errorf("market buy settlement broadcast failed: %w", brErr)
			}
		}
		payRes = builtRes
		if e.mem.DB() != nil && payRes != nil {
			_ = e.mem.DB().RecordPayment(store.PaymentRecord{
				Direction: store.PaymentDirOut,
				Sats:      payRes.Satoshis,
				Space:     firstNonEmpty(in.TargetSpace, target.Space, "personal"),
				OfferID:   target.OfferID,
				TxID:      payRes.TxID,
				Kind:      store.PaymentKindPool,
			})
		}
		return e.recordCompletedBuy(target, targetSpace, payRes, adopted, originOK, sellerCredited), nil
	}

	adopted, originOK, sellerCredited, deliverErr := e.fulfillAndAdoptPurchase(ctx, target, targetSpace, in.SellerURL, nil)
	if deliverErr != nil || !adopted {
		if deliverErr != nil {
			return nil, fmt.Errorf("market buy: free delivery or adoption failed for %s: %w", target.OfferID, deliverErr)
		}
		return nil, fmt.Errorf("market buy: free delivery or adoption failed for %s", target.OfferID)
	}
	return e.recordCompletedBuy(target, targetSpace, nil, adopted, originOK, sellerCredited), nil
}

func (e *Engine) recordCompletedBuy(
	target *MarketListingRecord,
	targetSpace string,
	payRes *nwallet.SendResult,
	adopted, originOK, sellerCredited bool,
) map[string]any {
	now := time.Now().Unix()

	var txid, dPrefix, dSuffix string
	var feeSats uint64
	status, evKind := "free", "free_drop"
	if payRes != nil {
		txid, feeSats = payRes.TxID, payRes.FeeSats
		dPrefix, dSuffix = payRes.DerivationPrefix, payRes.DerivationSuffix
		status = "settled"
		if target.ProductKind == bstack.MarketProductKeyRingPass {
			evKind = "keyring_buy"
		} else {
			evKind = "fragment_buy"
		}
	}

	purchasedCopy := *target
	purchasedCopy.Purchased = true
	purchasedCopy.AdoptedSpace = targetSpace
	purchasedCopy.OriginVerified = originOK
	purchasedCopy.PacketBase64, purchasedCopy.KeyRingJSON = "", ""

	sellerHdl := firstNonEmpty(target.SellerHandle, e.resolvePeerHandle(target.SellerPubHex))
	entry := MarketLedgerEntry{
		ID:                 fmt.Sprintf("led-buy-%s-%d", target.OfferID, now),
		AtUnix:             now,
		Direction:          "out",
		EventKind:          evKind,
		Headline:           fmt.Sprintf("Acquired %s from %s", summarizeFragmentRefs(target), sellerHdl),
		Space:              targetSpace,
		FragmentRefs:       collectRefStrings(target.Fragments),
		OfferID:            target.OfferID,
		CounterpartyHandle: sellerHdl,
		CounterpartyPubHex: target.SellerPubHex,
		HubURL:             firstSliceItem(target.ConfirmedHubs),
		GrossSats:          target.PriceSats + feeSats,
		FeeSats:            feeSats,
		NetSats:            target.PriceSats,
		Status:             status,
		TxID:               txid,
		DerivationPrefix:   dPrefix,
		DerivationSuffix:   dSuffix,
		ExpiresAt:          now + 7200,
	}
	if target.PriceSats == 0 {
		entry.Direction = "self"
	}

	e.mu.Lock()
	st := e.loadStateLocked()
	st.Purchased = upsertListingByID(st.Purchased, purchasedCopy)
	if !sellerCredited {
		if idx := slices.IndexFunc(st.Listings, func(r MarketListingRecord) bool { return r.OfferID == target.OfferID }); idx >= 0 {
			st.Listings[idx].Hits++
			if target.PriceSats > 0 {
				st.Listings[idx].SoldCount++
				st.Listings[idx].EarnedSats += target.PriceSats
			}
		}
	}
	st.History = prependHistory(st.History, entry)
	_ = e.saveStateLocked(st)
	e.mu.Unlock()

	e.emitEvent("bought", map[string]any{
		"offerId":      target.OfferID,
		"fragments":    collectRefStrings(target.Fragments),
		"sellerHandle": entry.CounterpartyHandle,
		"hubUrl":       entry.HubURL,
		"sats":         target.PriceSats,
		"feeSats":      feeSats,
		"txid":         txid,
		"adopted":      adopted,
	})
	return map[string]any{"ok": true, "listing": purchasedCopy, "ledgerEntry": entry, "adopted": adopted, "adoptedSpace": targetSpace}
}

type preparedArtifact struct {
	title          string
	summary        string
	fragments      []bstack.ListedFragmentRef
	shared         []MarketPreviewItem
	keptPrivate    []MarketPreviewItem
	packetB64      string
	keyRingJSON    string
	recipientPub   string
	maxAccessLevel int
}

func (e *Engine) prepareListingArtifact(ctx context.Context, space, kind, accessTier, selfHandle string, in PublishInput) (*preparedArtifact, error) {
	if kind == bstack.MarketProductKeyRingPass {
		return e.prepareKeyRingArtifact(ctx, space, in)
	}
	incLineage := true
	if in.IncludeLineage != nil {
		incLineage = *in.IncludeLineage
	}
	isPrivateE2E := accessTier == "context_e2e" || accessTier == "vault_e2e"
	// Paid private E2E listings NEVER deliver bbox envelopes or materialize plaintext at publish time:
	// we preview metadata now and package + seal E2E per verified buyer ONLY inside POST /v1/market/fulfill after payment!
	deferPrivatePackage := !in.DryRun && isPrivateE2E && in.PriceSats > 0
	shareReq := map[string]any{
		"space":             space,
		"seq":               in.Seq,
		"seqs":              in.Seqs,
		"includeLineage":    incLineage,
		"deliveryMode":      accessTier,
		"ownerVaultRelease": accessTier == "vault_e2e" && in.OwnerVaultConfirmed,
		"fromHandle":        selfHandle,
		"recipientPubHex":   strings.TrimSpace(in.RecipientHandle),
		"viaHub":            firstSliceItem(e.activeHubs(in.Hubs)),
		"title":             strings.TrimSpace(in.Title),
		"dryRun":            in.DryRun || deferPrivatePackage,
		"wholeSpace":        in.Seq == 0 && len(in.Seqs) == 0,
		"deliverBbox":       !in.DryRun && isPrivateE2E && in.PriceSats == 0 && strings.TrimSpace(in.RecipientHandle) != "",
		"bboxHubUrl":        firstSliceItem(e.activeHubs(in.Hubs)),
		"priceSats":         in.PriceSats,
	}
	var shareOut struct {
		SourceSeq            int64               `json:"sourceSeq"`
		SelectedSeqs         []int64             `json:"selectedSeqs"`
		MaxAccessLevel       int                 `json:"maxAccessLevel"`
		DeliveryMode         string              `json:"deliveryMode"`
		Title                string              `json:"title"`
		QualityTier          string              `json:"qualityTier"`
		ResolvedRecipientPub string              `json:"resolvedRecipientPub"`
		Shared               []MarketPreviewItem `json:"shared"`
		KeptPrivate          []MarketPreviewItem `json:"keptPrivate"`
		SanitizedMD          string              `json:"sanitizedMarkdown"`
		PacketBase64         string              `json:"packetBase64"`
	}
	if err := e.callCompanionJSON(ctx, http.MethodPost, "/v1/share", shareReq, &shareOut); err != nil {
		return nil, fmt.Errorf("market publish preview via memory companion: %w", err)
	}
	seq := uint64(max(in.Seq, max(shareOut.SourceSeq, 1))) // #nosec G115 -- clamped >= 1
	title := firstNonEmpty(strings.TrimSpace(in.Title), strings.TrimSpace(shareOut.Title), fmt.Sprintf("%s#%d", space, seq))
	badge := firstNonEmpty(strings.TrimSpace(shareOut.QualityTier), "verify_pass")
	previewLine := extractCleanTeaser(shareOut.SanitizedMD)
	switch accessTier {
	case "vault_e2e":
		// Never place raw Vault secret snippets in public Hub OfferAd previews!
		previewLine = ""
	case "context_e2e":
		previewLine = "Sealed E2E private Context memory (Hub shows redacted teaser only)"
	}
	frags := []bstack.ListedFragmentRef{{
		Ref:         fmt.Sprintf("%s#%d", space, seq),
		Space:       space,
		Seq:         seq,
		Title:       title,
		Kind:        "fix",
		ProofBadge:  badge,
		Preview:     previewLine,
		AccessLevel: in.AccessLevel,
	}}
	for _, extraSeq := range in.Seqs {
		if extraSeq <= 0 || uint64(extraSeq) == seq {
			continue
		}
		uSeq := uint64(extraSeq)
		frags = append(frags, bstack.ListedFragmentRef{
			Ref: fmt.Sprintf("%s#%d", space, uSeq), Space: space, Seq: uSeq,
			Title: fmt.Sprintf("%s#%d", space, uSeq), Kind: "note", ProofBadge: badge, AccessLevel: in.AccessLevel,
		})
	}
	return &preparedArtifact{
		title: title, summary: previewLine, fragments: frags,
		shared: shareOut.Shared, keptPrivate: shareOut.KeptPrivate,
		packetB64: shareOut.PacketBase64, recipientPub: shareOut.ResolvedRecipientPub,
		maxAccessLevel: max(shareOut.MaxAccessLevel, inferredLevelFromMode(shareOut.DeliveryMode)),
	}, nil
}

func (e *Engine) prepareKeyRingArtifact(ctx context.Context, space string, in PublishInput) (*preparedArtifact, error) {
	minE := max(in.MinEpoch, 1)
	maxE := max(in.MaxEpoch, minE+4)
	title := firstNonEmpty(strings.TrimSpace(in.Title), fmt.Sprintf("%s · Live Epoch %d–%d Pass", space, minE, maxE))
	var krJSON string
	if !in.DryRun {
		var krOut map[string]any
		err := e.callCompanionJSON(ctx, http.MethodPost, "/v1/spaces/"+url.PathEscape(space)+"/keyring", map[string]any{
			"space": space, "publicOnly": true, "minEpoch": minE, "maxEpoch": maxE,
		}, &krOut)
		if err == nil {
			if raw, mErr := json.Marshal(krOut["keyRing"]); mErr == nil {
				krJSON = string(raw)
			}
		} else if e.mem != nil {
			if kr, iErr := e.mem.IssueOwnerKeyRing(ctx, space, minE, maxE, []int{0}, nil); iErr == nil {
				if raw, mErr := json.Marshal(kr); mErr == nil {
					krJSON = string(raw)
				}
			}
		}
	}
	return &preparedArtifact{
		title:   title,
		summary: fmt.Sprintf("Epoch-bounded KeyRing [%d..%d] (Public level only; O(1) revocation on RotateEpoch)", minE, maxE),
		fragments: []bstack.ListedFragmentRef{{
			Ref: fmt.Sprintf("%s#E%d..E%d", space, minE, maxE), Space: space, Seq: minE,
			Title: title, Kind: "keyring", ProofBadge: fmt.Sprintf("E%d..E%d", minE, maxE), AccessLevel: 0,
		}},
		shared:      []MarketPreviewItem{{Kind: "keyring_scope", Label: fmt.Sprintf("Public fragments in %q across Epochs %d..%d", space, minE, maxE)}},
		keptPrivate: []MarketPreviewItem{{Kind: "vault_isolated", Label: "All Context (level 25) and Vault ([!LOCK] / bsecret:// level 80) keys excluded mathematically"}},
		keyRingJSON: krJSON,
	}, nil
}

func (e *Engine) callCompanionJSON(ctx context.Context, method, relPath string, reqBody, out any) error {
	e.mu.Lock()
	baseURL := e.companionURL
	e.mu.Unlock()
	_, _, netName := e.selfIdentity()
	if baseURL == "" {
		baseURL = strings.TrimSpace(os.Getenv("NEKTAR_MEMORY_URL"))
	}
	if baseURL == "" {
		baseURL = "http://127.0.0.1:18422"
		if netName == "testnet" || netName == "test" {
			baseURL = "http://127.0.0.1:18432"
		}
	}
	if !sysutil.IsLoopbackEndpointURL(baseURL) {
		return errors.New("refusing non-loopback memory companion URL")
	}
	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(baseURL, "/")+relPath, bodyReader) //nolint:gosec // G704: strictly loopback companion URL verified above
	if err != nil {
		return err
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if tok := e.readCompanionToken(netName); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := e.httpClient.Do(req) //nolint:gosec // G704: strictly loopback companion URL verified above
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("companion HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(rawResp)))
	}
	if out != nil && len(rawResp) > 0 {
		return json.Unmarshal(rawResp, out)
	}
	return nil
}

func (e *Engine) readCompanionToken(netName string) string {
	for _, k := range []string{"NEKTAR_MEMORY_TOKEN", "NEKTAR_HTTP_TOKEN"} {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	dir := strings.TrimSpace(e.dataDir)
	if dir == "" && e.mem != nil && e.mem.Chain() != nil {
		dir = e.mem.Chain().DataDir()
	}
	if dir == "" {
		dir = protocol.ProfileDataDir("", protocol.ResolveEffectiveNetwork(netName, ""))
	}
	for _, candidate := range []string{filepath.Join(dir, "memory", "http-token"), filepath.Join(dir, "http-token")} {
		if raw, err := os.ReadFile(filepath.Clean(candidate)); err == nil {
			if tok := strings.TrimSpace(string(raw)); tok != "" {
				return tok
			}
		}
	}
	return ""
}

func (e *Engine) signMarketArtifact(ctx context.Context, artifact bstack.SignedCBORArtifact) (string, error) {
	if e.mem != nil && e.mem.Chain() != nil && e.mem.Chain().WalletInterface() != nil {
		return bstack.SignArtifactWithWallet(ctx, e.mem.Chain().WalletInterface(), artifact)
	}
	return "", errors.New("brc-100 wallet interface unavailable for signing market artifact")
}
