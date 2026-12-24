package offers

import (
	"encoding/json"
	"errors"
	"log"
	"sort"
	"strings"
	"time"
)

// ErrOfferNotMounted is returned fail-closed when an AI agent attempts to query an external
// paid Hub offer that the local human owner has not activated as a Trusted Mount.
var ErrOfferNotMounted = errors.New("ERR_OFFER_NOT_MOUNTED: external offer is not activated as a Trusted Mount (enable it in Market -> Discover first)")

// PublicMemorySnippet is one deterministic Level-0 Public-zone Markdown snippet returned
// alongside a verified BRC-105 nektarr1.* oracle verdict.
type PublicMemorySnippet struct {
	Space         string `json:"space"`
	Seq           int64  `json:"seq"`
	Path          string `json:"path"`
	Text          string `json:"text"`
	ContentSHA256 string `json:"contentSha256"`
	CommitHash    string `json:"commitHash,omitempty"`
}

// TrustedMount is an explicit owner-approved allowlist entry permitting local AI agents
// to auto-query a specific external BRC-105 Hub offer within MaxPriceSats and SpendGuard caps.
type TrustedMount struct {
	OfferID        string `json:"offerId"`
	HubURL         string `json:"hubUrl"`
	Title          string `json:"title,omitempty"`
	Shard          string `json:"shard,omitempty"`
	ProviderPubHex string `json:"providerPubHex,omitempty"`
	MaxPriceSats   uint64 `json:"maxPriceSats"`
	Enabled        bool   `json:"enabled"`
	Queries        int    `json:"queries"`
	SpentSats      uint64 `json:"spentSats"`
	UpdatedAt      int64  `json:"updatedAt"`
}

func (s *Store) replayMounts() map[string]TrustedMount {
	out := make(map[string]TrustedMount)
	s.replayStateFrags(policiesShard, kindTrustedOfferMount, func(key string, payload json.RawMessage) {
		if strings.TrimSpace(key) == "" {
			return
		}
		if string(payload) == "null" {
			delete(out, key)
			return
		}
		var tm TrustedMount
		if json.Unmarshal(payload, &tm) == nil {
			out[key] = tm
		}
	})
	return out
}

// ListMounts returns all configured Trusted Mounts sorted by HubURL and OfferID.
func (s *Store) ListMounts() []TrustedMount {
	if s == nil || s.db == nil {
		return []TrustedMount{}
	}
	m := s.replayMounts()
	if len(m) == 0 {
		return []TrustedMount{}
	}
	out := make([]TrustedMount, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].HubURL != out[j].HubURL {
			return out[i].HubURL < out[j].HubURL
		}
		return out[i].OfferID < out[j].OfferID
	})
	return out
}

// GetMount resolves a Trusted Mount by (hubURL, offerID), or by offerID alone when hubURL is omitted
// and exactly one active mount matches offerID.
func (s *Store) GetMount(hubURL, offerID string) (*TrustedMount, bool) {
	if s == nil || s.db == nil {
		return nil, false
	}
	id := strings.ToLower(strings.TrimSpace(offerID))
	if id == "" {
		return nil, false
	}
	m := s.replayMounts()
	if len(m) == 0 {
		return nil, false
	}
	if strings.TrimSpace(hubURL) != "" {
		if v, ok := m[compositeKey(hubURL, id)]; ok {
			cp := v
			return &cp, true
		}
		return nil, false
	}
	var match *TrustedMount
	for _, v := range m {
		if strings.ToLower(strings.TrimSpace(v.OfferID)) == id && v.Enabled {
			if match != nil {
				return nil, false // ambiguous across multiple hubs when hubURL omitted
			}
			cp := v
			match = &cp
		}
	}
	if match != nil {
		return match, true
	}
	return nil, false
}

// SaveMount creates or updates a Trusted Mount allowlist entry.
func (s *Store) SaveMount(in TrustedMount) (TrustedMount, error) {
	if s == nil || s.db == nil {
		return TrustedMount{}, errors.New("offers: store unavailable")
	}
	in.HubURL = strings.TrimRight(strings.TrimSpace(in.HubURL), "/")
	in.OfferID = strings.ToLower(strings.TrimSpace(in.OfferID))
	key := compositeKey(in.HubURL, in.OfferID)
	if key == "" {
		return TrustedMount{}, errors.New("offers: hubUrl and offerId are required for Trusted Mount")
	}
	if in.MaxPriceSats == 0 {
		return TrustedMount{}, errors.New("offers: maxPriceSats must be > 0 for Trusted Mount")
	}
	m := s.replayMounts()
	if prev, exists := m[key]; exists {
		in.Queries = prev.Queries
		in.SpentSats = prev.SpentSats
		if in.Title == "" {
			in.Title = prev.Title
		}
		if in.Shard == "" {
			in.Shard = prev.Shard
		}
		if in.ProviderPubHex == "" {
			in.ProviderPubHex = prev.ProviderPubHex
		}
	}
	in.UpdatedAt = time.Now().Unix()
	if err := s.putStateFrag(policiesShard, kindTrustedOfferMount, key, in); err != nil {
		return TrustedMount{}, err
	}
	return in, nil
}

// DeleteMount removes a Trusted Mount entry.
func (s *Store) DeleteMount(hubURL, offerID string) error {
	if s == nil || s.db == nil {
		return nil
	}
	key := compositeKey(hubURL, offerID)
	if key == "" {
		return errors.New("offers: hubUrl and offerId are required")
	}
	return s.putStateFrag(policiesShard, kindTrustedOfferMount, key, nil)
}

// RecordMountSpend increments settled query count and satoshis spent on a Trusted Mount.
func (s *Store) RecordMountSpend(hubURL, offerID string, sats uint64) {
	if s == nil || s.db == nil {
		return
	}
	key := compositeKey(hubURL, offerID)
	if key == "" {
		return
	}
	m := s.replayMounts()
	if v, ok := m[key]; ok {
		v.Queries++
		v.SpentSats += sats
		if err := s.putStateFrag(policiesShard, kindTrustedOfferMount, key, v); err != nil {
			log.Printf("offers: persist mount spend for %s: %v", key, err)
		}
	}
}

// HasActivePaidMounts reports whether at least one enabled Trusted Mount exists.
func (s *Store) HasActivePaidMounts() bool {
	for _, m := range s.ListMounts() {
		if m.Enabled && m.MaxPriceSats > 0 {
			return true
		}
	}
	return false
}
