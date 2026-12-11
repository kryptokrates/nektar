package market

import (
	"encoding/hex"
	"sort"
	"strings"

	"github.com/kryptokrates/nektar/internal/bstack"
)

// ScoredOffer ranks a candidate OfferAd deterministically using integer basis points.
type ScoredOffer struct {
	Offer       bstack.OfferAd `json:"offer"`
	ScoreBP     int64          `json:"scoreBp"`
	BaseScoreBP int64          `json:"baseScoreBp,omitempty"`
	Reason      string         `json:"reason"`
}

// RankOffers filters and ranks candidate Capsule OfferAds deterministically by price efficiency,
// domain match, direct/key-commit readiness, and operator preferred sellers.
func RankOffers(want bstack.WantAd, offers []bstack.OfferAd, pol *Policy) []ScoredOffer {
	ranked := make([]ScoredOffer, 0, len(offers))
	for _, o := range offers {
		if want.Net == "main" || want.Net == "testnet" {
			leafRaw, lErr := hex.DecodeString(strings.TrimSpace(o.Leaf))
			if lErr != nil || len(leafRaw) != 32 {
				continue
			}
		}
		if want.MaxSats > 0 && o.PriceSats > want.MaxSats {
			continue
		}
		if pol != nil && pol.CanSpendForDomains(o.Pub, want.Domains, o.PriceSats) != nil {
			continue
		}
		score := scoreOffer(want, o, pol)
		ranked = append(ranked, ScoredOffer{
			Offer:       o,
			ScoreBP:     score,
			BaseScoreBP: score,
			Reason:      "eligible",
		})
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].ScoreBP != ranked[j].ScoreBP {
			return ranked[i].ScoreBP > ranked[j].ScoreBP
		}
		if ranked[i].Offer.PriceSats != ranked[j].Offer.PriceSats {
			return ranked[i].Offer.PriceSats < ranked[j].Offer.PriceSats
		}
		return ranked[i].Offer.OfferID < ranked[j].Offer.OfferID
	})
	return ranked
}

func scoreOffer(want bstack.WantAd, o bstack.OfferAd, pol *Policy) int64 {
	var score int64 = 3000
	if want.MaxSats > 0 && o.PriceSats <= want.MaxSats {
		score = int64(((want.MaxSats - o.PriceSats) * 6000) / want.MaxSats) //nolint:gosec // G115: ratio bounded in [0, 6000]
	}
	if o.Direct {
		score += 1500
	}
	if o.KeyCommitHex != "" && o.ChirpURL != "" {
		score += 1500
	}
	if !o.IsHub {
		score += 250
	}
	if HasExactUserDomainOverlap(want.Domains, o.Domains) {
		score += 4500
	}
	if pol != nil && pol.IsPreferredSeller(o.Pub) {
		score += 1000
	}
	return score
}
