package offers

import (
	"context"
	"encoding/json"
	"errors"
)

const (
	policiesShard = "__policies__"
	accessShard   = "__access__"

	kindPublishedOffer        = "published-offer"
	kindPublishedOfferByShard = "published-offer-shard"
	kindTrustedOfferMount     = "trusted-offer-mount"
	kindTrippedOfferProvider  = "tripped-offer-provider"
	kindKnownOfferProvider    = "known-offer-provider"
	kindOracleFraudProof      = "oracle-fraud-proof"
)

// FragAppendFunc appends a signed, HDP-verified state fragment to a reserved system shard.
type FragAppendFunc func(ctx context.Context, shard, kind, key string, payload any) error

// FragReplayFunc replays valid signed state fragments of kind in chronological sequence order.
type FragReplayFunc func(shard, kind string, fn func(key string, payload json.RawMessage))

// SetFragHooks wires judge.Service's ECDSA-signed fragment store hooks into offers.Store.
func (s *Store) SetFragHooks(appendFn FragAppendFunc, replayFn FragReplayFunc) {
	if s == nil {
		return
	}
	s.appendFrag = appendFn
	s.replayFrags = replayFn
}

func (s *Store) putStateFrag(shard, kind, key string, payload any) error {
	if s == nil || s.db == nil {
		return nil
	}
	if s.appendFrag == nil {
		return errors.New("offers: signed fragment hooks not configured")
	}
	return s.appendFrag(context.Background(), shard, kind, key, payload)
}

func (s *Store) replayStateFrags(shard, kind string, fn func(key string, payload json.RawMessage)) {
	if s == nil || s.db == nil || s.replayFrags == nil {
		return
	}
	s.replayFrags(shard, kind, fn)
}
