package judge

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"
)

const kindKeyLifecycleEvent = "key-lifecycle"

// KeyLifecycleEvent records a signing/confidentiality epoch creation, rotation, or revocation fragment.
type KeyLifecycleEvent struct {
	ID               string `json:"id"`
	Epoch            uint64 `json:"epoch"`
	Action           string `json:"action"`
	At               int64  `json:"at"`
	PubKeyPrefix     string `json:"pubKeyPrefix"`
	Reason           string `json:"reason"`
	ValidBeforeEpoch uint64 `json:"validBeforeEpoch,omitempty"`
}

// KeyLifecycleState is the replayed projection of signed key-lifecycle fragments in __revocations__.
type KeyLifecycleState struct {
	ActiveEpoch     uint64              `json:"activeEpoch"`
	Status          string              `json:"status"`
	Scheme          string              `json:"scheme"`
	ActivePubPrefix string              `json:"activePubPrefix"`
	RotatedCount    int                 `json:"rotatedCount"`
	RevokedEpochs   []uint64            `json:"revokedEpochs"`
	LastRotatedAt   int64               `json:"lastRotatedAt,omitempty"`
	Events          []KeyLifecycleEvent `json:"events"`
}

func (s *Service) defaultKeyLifecycle() KeyLifecycleState {
	pubPrefix := "local-key"
	if s != nil && s.port != nil {
		if hex := s.port.IdentityPubHex(); len(hex) > 0 {
			if len(hex) > 16 {
				hex = hex[:16]
			}
			pubPrefix = hex
		}
	}
	now := time.Now().Unix()
	return KeyLifecycleState{
		ActiveEpoch: 1, Status: "active", Scheme: "CLKA v3 Two-Party ECDH · secp256k1",
		ActivePubPrefix: pubPrefix, RevokedEpochs: []uint64{},
		Events: []KeyLifecycleEvent{{
			ID: fmt.Sprintf("kl-%d-1", now), Epoch: 1, Action: "created",
			At: now, PubKeyPrefix: pubPrefix, Reason: "Initial identity & CLKA epoch initialized",
		}},
	}
}

// KeyLifecycleState replays signed key-lifecycle fragments from __revocations__.
func (s *Service) KeyLifecycleState() KeyLifecycleState {
	st := s.defaultKeyLifecycle()
	if s == nil || s.db == nil {
		return st
	}
	frags, err := s.db.ListFragments(RevocationsShard)
	if err != nil {
		return st
	}
	var events []KeyLifecycleEvent
	for _, f := range slices.Backward(frags) {
		if f.Forgotten || len(f.Data) == 0 || !strictStoredFragmentHDPValid(f) {
			continue
		}
		var env struct {
			Kind  string            `json:"kind"`
			Event KeyLifecycleEvent `json:"event"`
		}
		if json.Unmarshal(f.Data, &env) != nil || env.Kind != kindKeyLifecycleEvent {
			continue
		}
		ev := env.Event
		if ev.Epoch > st.ActiveEpoch {
			st.ActiveEpoch = ev.Epoch
		}
		if ev.Action == "revoked" && !slices.Contains(st.RevokedEpochs, ev.Epoch) {
			st.RevokedEpochs = append(st.RevokedEpochs, ev.Epoch)
		}
		if ev.Action == "rotated" || ev.Action == "revoked" {
			st.RotatedCount++
			if ev.At > st.LastRotatedAt {
				st.LastRotatedAt = ev.At
			}
		}
		events = append(events, ev)
	}
	if len(events) > 0 {
		if len(events) > 30 {
			events = events[:30]
		}
		st.Events = events
	}
	return st
}

// RecordKeyLifecycleMutation appends a signed rotation or revocation event fragment to __revocations__.
func (s *Service) RecordKeyLifecycleMutation(ctx context.Context, action string, targetEpoch, rotEp uint64, reason string) (KeyLifecycleState, error) {
	st := s.KeyLifecycleState()
	now := time.Now().Unix()
	evEpoch := rotEp
	if action == "revoked" {
		if targetEpoch == 0 {
			targetEpoch = st.ActiveEpoch
		}
		evEpoch = targetEpoch
	} else if evEpoch <= st.ActiveEpoch {
		evEpoch = st.ActiveEpoch + 1
	}
	ev := KeyLifecycleEvent{
		ID: fmt.Sprintf("kl-%d-%d", now, evEpoch), Epoch: evEpoch, Action: action,
		At: now, PubKeyPrefix: st.ActivePubPrefix, Reason: reason,
	}
	if action == "rotated" {
		ev.ValidBeforeEpoch = evEpoch
	}
	if _, _, err := s.CommitSystemAuditRecord(ctx, RevocationsShard, kindKeyLifecycleEvent, map[string]any{
		"kind": kindKeyLifecycleEvent, "event": ev,
	}, false); err != nil {
		return st, err
	}
	return s.KeyLifecycleState(), nil
}
