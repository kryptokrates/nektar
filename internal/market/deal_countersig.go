package market

import (
	"context"
	crand "crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/discovery"
)

// DealCountersigMessage delivers the buyer's countersigned DealReceipt (`BuyerSig`) back to the seller
// so seller books reconcile `countersig_owed` with a cryptographically bilateral receipt.
type DealCountersigMessage struct {
	DealID           string `json:"dealId"`
	OfferID          string `json:"offerId"`
	BuyerPub         string `json:"buyerPub"`
	DealReceiptToken string `json:"dealReceiptToken"`
}

func activeMarketNet(port *chain.Port) string {
	if port != nil {
		if n := strings.TrimSpace(port.Network()); n != "" {
			return n
		}
	}
	return "testnet"
}

func randomBRC29PairB64() (string, string, error) {
	var b1, b2 [16]byte
	if _, err := crand.Read(b1[:]); err != nil {
		return "", "", err
	}
	if _, err := crand.Read(b2[:]); err != nil {
		return "", "", err
	}
	return base64.StdEncoding.EncodeToString(b1[:]), base64.StdEncoding.EncodeToString(b2[:]), nil
}

// DeliverBuyerCountersig sends the buyer's countersigned DealReceipt to the seller over HTTP (when endpoint is direct)
// and/or LightBSV `tm_bbox_<office>` (`deal_countersig`).
func (e *Engine) DeliverBuyerCountersig(ctx context.Context, dr DealReceipt, sellerEndpoint string) {
	if e == nil || dr.BuyerSig == "" || dr.SellerSig == "" {
		return
	}
	tok, err := EncodeDealReceiptToken(dr)
	if err != nil {
		return
	}
	msg := DealCountersigMessage{
		DealID:           dr.DealID,
		OfferID:          dr.OfferID,
		BuyerPub:         dr.BuyerPub,
		DealReceiptToken: tok,
	}
	body, err := json.Marshal(msg)
	if err != nil {
		return
	}

	br := e.getBroker()
	if ep := strings.TrimRight(strings.TrimSpace(sellerEndpoint), "/"); ep != "" && br != nil && br.httpClient != nil && e.mem != nil && e.mem.Chain() != nil && e.mem.Chain().WalletInterface() != nil {
		if resp, _, hErr := discovery.FetchWithBRC104And105Detailed(
			ctx,
			e.mem.Chain(),
			br.httpClient,
			nil,
			nil,
			"receipt_countersig",
			http.MethodPost,
			ep+"/v1/market/receipt-countersig",
			map[string]string{"Content-Type": "application/json"},
			body,
		); hErr == nil && resp != nil {
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return
			}
		}
	}

	if br != nil && br.disc != nil {
		hosts := br.peerBboxHosts(ctx, dr.SellerPub, br.disc.ActiveHosts()) //nolint:contextcheck // external non-ctx dependency
		if len(hosts) > 0 {
			_ = br.sendBboxCarrierMessage(ctx, bboxSendInput{
				Hosts:        hosts,
				Office:       br.PrimaryBboxOffice(),
				RecipientPub: dr.SellerPub,
				DealID:       dr.DealID,
				Kind:         "deal_countersig",
				NowTS:        time.Now().Unix(),
				TTLSeconds:   86400,
				BodyRaw:      body,
			})
		}
	}
}

// HandleDealCountersig processes an incoming buyer DealCountersigMessage on the seller
// and fulfills `countersig_owed` with the verified bilateral DealReceipt.
func (e *Engine) HandleDealCountersig(_ context.Context, msg DealCountersigMessage) error {
	if e == nil || e.mem == nil || e.mem.DB() == nil {
		return errors.New("market: memory db unavailable")
	}
	dr, err := DecodeDealReceiptToken(msg.DealReceiptToken)
	if err != nil {
		return err
	}
	netName := activeMarketNet(e.mem.Chain())
	vr := VerifyDealReceiptForNetwork(*dr, netName, true)
	if !vr.OK || !vr.Bilateral {
		return errors.New("market: countersigned receipt verification failed: " + vr.Error)
	}
	if !strings.EqualFold(dr.SellerPub, e.salePubHex()) {
		return errors.New("market: countersigned receipt sellerPub does not belong to this node")
	}

	db := e.mem.DB()
	sellDealID := "sell-" + dr.OfferID
	dRec, gErr := db.GetDeal(sellDealID)
	if gErr != nil && dr.DealID != "" {
		dRec, gErr = db.GetDeal(dr.DealID)
		if gErr == nil {
			sellDealID = dRec.DealID
		}
	}
	if gErr != nil {
		return gErr
	}
	if len(dr.PaymentBEEF) == 0 && len(dRec.PaymentBEEF) > 0 {
		dr.PaymentBEEF = dRec.PaymentBEEF
	}
	rawJSON, _ := json.Marshal(dr)
	dRec.DealReceiptJSON = rawJSON
	return db.SettleDealAndFulfillObligations(
		dRec,
		[]string{ObligationID(sellDealID, ObligationCountersigOwed)},
		nil,
	)
}

func (b *Broker) handleBboxDealCountersig(ctx context.Context, fromPubHex, _ string, plainBody []byte) error {
	if b == nil || b.engine == nil || len(plainBody) == 0 {
		return nil
	}
	var msg DealCountersigMessage
	if err := json.Unmarshal(plainBody, &msg); err != nil {
		return nil //nolint:nilerr // drop malformed unsolicited countersig so bbox sync marks tx seen
	}
	if fromPubHex != "" && msg.BuyerPub != "" && !strings.EqualFold(fromPubHex, msg.BuyerPub) {
		return nil
	}
	return b.engine.HandleDealCountersig(ctx, msg)
}
