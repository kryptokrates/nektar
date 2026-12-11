package market

import (
	"context"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar/internal/bstack"
)

func TestTopicClusterDeterministicFallback(t *testing.T) {
	// 1. Deterministic offline fallback correlates "calisthenics" and "sports" into the exact same cluster.
	r1 := ClassifyTopic(context.Background(), nil, "calisthenics", "")
	r2 := ClassifyTopic(context.Background(), nil, "sports", "")
	if r1.Cluster != "sports-fitness" || r2.Cluster != "sports-fitness" {
		t.Fatalf("expected both calisthenics and sports in sports-fitness, got %+v and %+v", r1, r2)
	}
	if r1.ClusterTag != "cluster:sports-fitness" || r1.Label != "Sports & Fitness" {
		t.Fatalf("unexpected cluster metadata: %+v", r1)
	}

	// 2. Expanded domains converge onto the exact same overlay lane.
	sellDoms := ExpandDomainsWithCorrelations(context.Background(), nil, []string{"calisthenics"}, "", nil)
	wantDoms := ExpandDomainsWithCorrelations(context.Background(), nil, []string{"sports"}, "", nil)
	sellLanes := lanesForDomains("memory", sellDoms)
	wantLanes := lanesForDomains("memory", wantDoms)
	sharedLane := bstack.LaneOf("memory", "cluster:sports-fitness")
	foundSell, foundWant := false, false
	for _, l := range sellLanes {
		if l == sharedLane {
			foundSell = true
		}
	}
	for _, l := range wantLanes {
		if l == sharedLane {
			foundWant = true
		}
	}
	if !foundSell || !foundWant {
		t.Fatalf("expected calisthenics (%v) and sports (%v) to share lane %s", sellLanes, wantLanes, sharedLane)
	}
}

func TestTopicClusterExactMatchBonusAndPolicySafety(t *testing.T) {
	// Exact user-domain overlap beats cluster-only overlap on equal price.
	want := bstack.WantAd{
		WantID:  "w1",
		Net:     "memory",
		Domains: []string{"calisthenics", "cluster:sports-fitness"},
		MaxSats: 200,
	}
	exactOffer := bstack.OfferAd{
		OfferID:   "o-exact",
		WantID:    "w1",
		Pub:       "seller-exact",
		Domains:   []string{"calisthenics", "cluster:sports-fitness"},
		PriceSats: 100,
	}
	clusterOffer := bstack.OfferAd{
		OfferID:   "o-cluster",
		WantID:    "w1",
		Pub:       "seller-cluster",
		Domains:   []string{"sports", "cluster:sports-fitness"},
		PriceSats: 100,
	}
	ranked := RankOffers(want, []bstack.OfferAd{clusterOffer, exactOffer}, nil)
	if len(ranked) != 2 || ranked[0].Offer.OfferID != "o-exact" {
		t.Fatalf("expected exact-domain offer ranked first, got %+v", ranked)
	}
	if ranked[0].ScoreBP <= ranked[1].ScoreBP {
		t.Fatalf("expected exact-topic priority bonus, got exact=%d cluster=%d", ranked[0].ScoreBP, ranked[1].ScoreBP)
	}
	// Exact user-domain offer at 45 sats must still beat a cheaper cluster-only underbidder at 34 sats.
	exactHigher := bstack.OfferAd{
		OfferID:   "o-exact-run",
		WantID:    "w1",
		Pub:       "seller-run",
		Domains:   []string{"calisthenics", "cluster:sports-fitness"},
		PriceSats: 45,
	}
	clusterCheaper := bstack.OfferAd{
		OfferID:   "o-cluster-swim",
		WantID:    "w1",
		Pub:       "seller-swim",
		Domains:   []string{"sports", "cluster:sports-fitness"},
		PriceSats: 34,
	}
	rankedAntiHijack := RankOffers(want, []bstack.OfferAd{clusterCheaper, exactHigher}, nil)
	if len(rankedAntiHijack) != 2 || rankedAntiHijack[0].Offer.OfferID != "o-exact-run" {
		t.Fatalf("expected exact-domain offer to beat cheaper cluster-only underbidder, got %+v", rankedAntiHijack)
	}

	// Policy AllowedDomains cannot be bypassed by cluster expansion.
	pol := &Policy{
		MaxSatsPerDeal: 500,
		MaxSatsPerDay:  1000,
		AllowedDomains: []string{"ops"},
	}
	if err := pol.CanSpendForDomains("seller-x", []string{"calisthenics", "cluster:sports-fitness"}, 100); err == nil {
		t.Fatalf("expected disallowed domain to be rejected even with cluster tag")
	}
}

func TestHasExactUserDomainOverlapIgnoresClusterTags(t *testing.T) {
	if HasExactUserDomainOverlap([]string{"sports", "cluster:sports-fitness"}, []string{"calisthenics", "cluster:sports-fitness"}) {
		t.Fatalf("cluster-only overlap must not count as exact user domain overlap")
	}
	if !HasExactUserDomainOverlap([]string{"Sports", "cluster:sports-fitness"}, []string{"sports", "cluster:sports-fitness"}) {
		t.Fatalf("expected case-insensitive exact user domain overlap")
	}
	if !strings.HasPrefix(ClusterPrefix, "cluster:") {
		t.Fatalf("unexpected ClusterPrefix %q", ClusterPrefix)
	}
}

func TestSoftMultiClusterOffline(t *testing.T) {
	// Offline compound topic gets soft multi-membership (NOT a strict 1-parent bucket).
	det := ClassifyTopic(context.Background(), nil, "sports-nutrition", "")
	if len(det.Clusters) < 2 {
		t.Fatalf("expected multi-cluster membership for sports-nutrition, got %+v", det.Clusters)
	}
	hasSports, hasHealth := false, false
	for _, m := range det.Clusters {
		if m.Cluster == "sports-fitness" && m.Confidence >= 0.20 {
			hasSports = true
		}
		if m.Cluster == "science-health" && m.Confidence >= 0.20 {
			hasHealth = true
		}
	}
	if !hasSports || !hasHealth {
		t.Fatalf("expected both sports-fitness and science-health for sports-nutrition, got %+v", det.Clusters)
	}
}
