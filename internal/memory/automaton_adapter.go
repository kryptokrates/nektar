package memory

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/contracts"
	"github.com/kryptokrates/nektar/internal/core"
)

// AutomatonRuleSpec defines one human-readable deterministic transition delta(FromState, Symbol) = ToState
// for the L1 Rúnar NektarAutomaton covenant (kept strictly decoupled from general Datalog proofs).
type AutomatonRuleSpec struct {
	FromState string `json:"fromState"`
	Symbol    string `json:"symbol"` // e.g. "PROVEN:can_release_escrow" or "DENIED:can_release_escrow"
	ToState   string `json:"toState"`
}

// DeployAutomatonInput defines a finite-state L1 NektarAutomaton covenant configuration.
type DeployAutomatonInput struct {
	ID           string              `json:"id"`
	Shard        string              `json:"shard,omitempty"`
	InitialState string              `json:"initialState"`
	FinalStates  []string            `json:"finalStates"`
	Rules        []AutomatonRuleSpec `json:"rules"`
}

// StepAutomatonInput feeds a cryptographically verified Robot Judge verdict into an active Automaton.
type StepAutomatonInput struct {
	ID         string                      `json:"id"`
	Symbol     string                      `json:"symbol"` // must match a committed rule AND bind Transition verdict
	Transition core.AdjudicationTransition `json:"transition"`
}

// AutomatonRecord persists the full L1 NektarAutomaton covenant state & transition history in SQLite KV.
type AutomatonRecord struct {
	ID               string                  `json:"id"`
	Shard            string                  `json:"shard,omitempty"`
	CurrentLabel     string                  `json:"currentLabel"`
	FinalStates      []string                `json:"finalStates"`
	Rules            []AutomatonRuleSpec     `json:"rules"`
	OwnerPKHHex      string                  `json:"ownerPkhHex"`
	DeltaRootHex     string                  `json:"deltaRootHex"`
	FinalRootHex     string                  `json:"finalRootHex"`
	StateQHex        string                  `json:"stateQHex"`
	StepCount        uint64                  `json:"stepCount"`
	HistoryRootHex   string                  `json:"historyRootHex"`
	Halted           bool                    `json:"halted"`
	LockingScriptHex string                  `json:"lockingScriptHex"`
	Steps            []AutomatonStepSnapshot `json:"steps,omitempty"`
	UpdatedAt        int64                   `json:"updatedAt"`
}

// AutomatonStepSnapshot records one verified L1 covenant transition step together with its depth-8 Merkle proof.
type AutomatonStepSnapshot struct {
	StepNumber       uint64 `json:"stepNumber"`
	FromLabel        string `json:"fromLabel"`
	Symbol           string `json:"symbol"`
	ToLabel          string `json:"toLabel"`
	Verdict          string `json:"verdict"`
	TransitionID     string `json:"transitionId"`
	DerivationDigest string `json:"derivationDigest"`
	DeltaLeafIndex   int    `json:"deltaLeafIndex"`
	DeltaPathHex     string `json:"deltaPathHex"`
	DeltaDirsHex     string `json:"deltaDirsHex"`
	NextStateQHex    string `json:"nextStateQHex"`
	NextHistoryHex   string `json:"nextHistoryHex"`
	Timestamp        int64  `json:"timestamp"`
}

// HashAutomatonStateLabel deterministically maps a named state (e.g. "PENDING", "APPROVED", "SETTLED") to 32 bytes.
func HashAutomatonStateLabel(label string) []byte {
	return core.DSHA256(core.Concat([]byte("nektar:automaton:state:v1"), core.Field([]byte(strings.TrimSpace(label)))))
}

// HashAutomatonSymbolLabel deterministically maps a named input symbol (e.g. "PROVEN:release_escrow") to 32 bytes.
func HashAutomatonSymbolLabel(symbol string) []byte {
	return core.DSHA256(core.Concat([]byte("nektar:automaton:sym:v1"), core.Field([]byte(strings.TrimSpace(symbol)))))
}

// DeployAutomaton compiles a finite-state transition table into depth-8 Rúnar NektarAutomaton Merkle trees,
// constructs the exact L1 covenant locking script, and persists the initial state in SQLite KV.
func (s *Service) DeployAutomaton(ctx context.Context, in DeployAutomatonInput) (*AutomatonRecord, error) {
	id := strings.TrimSpace(in.ID)
	if id == "" {
		return nil, errors.New("memory: automaton id is required")
	}
	if strings.TrimSpace(in.InitialState) == "" || len(in.Rules) == 0 || len(in.FinalStates) == 0 {
		return nil, errors.New("memory: automaton requires initialState, at least one rule, and at least one finalState")
	}
	deltaTree, finalTree, err := buildAutomatonTrees(in.Rules, in.FinalStates)
	if err != nil {
		return nil, err
	}
	signPub, err := s.port.SigningPubKey(ctx)
	if err != nil {
		return nil, fmt.Errorf("memory: resolve automaton owner pubkey: %w", err)
	}
	ownerPKH := core.Hash160(signPub.Compressed())
	initQ := HashAutomatonStateLabel(in.InitialState)
	initHist := core.Zero32Bytes()

	state := contracts.AutomatonState{
		OwnerPKH:    ownerPKH,
		DeltaRoot:   deltaTree.Root(),
		FinalRoot:   finalTree.Root(),
		StateQ:      initQ,
		StepCount:   0,
		HistoryRoot: initHist,
		Halted:      false,
	}
	lockScript, err := contracts.EncodeAutomatonLockingScript(state)
	if err != nil {
		return nil, fmt.Errorf("memory: build NektarAutomaton locking script: %w", err)
	}

	rec := &AutomatonRecord{
		ID:               id,
		Shard:            strings.TrimSpace(in.Shard),
		CurrentLabel:     strings.TrimSpace(in.InitialState),
		FinalStates:      append([]string(nil), in.FinalStates...),
		Rules:            append([]AutomatonRuleSpec(nil), in.Rules...),
		OwnerPKHHex:      hex.EncodeToString(ownerPKH),
		DeltaRootHex:     hex.EncodeToString(state.DeltaRoot),
		FinalRootHex:     hex.EncodeToString(state.FinalRoot),
		StateQHex:        hex.EncodeToString(state.StateQ),
		StepCount:        0,
		HistoryRootHex:   hex.EncodeToString(state.HistoryRoot),
		Halted:           false,
		LockingScriptHex: hex.EncodeToString(lockScript.Bytes()),
		UpdatedAt:        time.Now().Unix(),
	}
	if err := s.db.SetJSON("automaton:"+id, rec); err != nil {
		return nil, err
	}
	return rec, nil
}

// GetAutomaton loads a persisted L1 NektarAutomaton covenant record by ID.
func (s *Service) GetAutomaton(id string) (*AutomatonRecord, error) {
	clean := strings.TrimSpace(id)
	if clean == "" {
		return nil, errors.New("memory: automaton id is required")
	}
	var rec AutomatonRecord
	if ok, err := s.db.GetJSON("automaton:"+clean, &rec); err != nil {
		return nil, err
	} else if !ok {
		return nil, fmt.Errorf("memory: automaton %q not found", clean)
	}
	return &rec, nil
}

// StepAutomatonWithVerdict verifies a signed Robot Judge AdjudicationTransition (PROVEN or DENIED),
// proves delta(q_{i-1}, sigma_i) = q_i in DeltaRoot, advances HistoryRoot and the Rúnar locking script,
// and persists the updated state atomically.
func (s *Service) StepAutomatonWithVerdict(ctx context.Context, in StepAutomatonInput) (*AutomatonRecord, error) {
	rec, err := s.GetAutomaton(in.ID)
	if err != nil {
		return nil, err
	}
	if rec.Halted {
		return nil, fmt.Errorf("memory: automaton %q is already halted in accepting state %q", rec.ID, rec.CurrentLabel)
	}
	if in.Transition.Verdict != core.VerdictProven && in.Transition.Verdict != core.VerdictDenied {
		return nil, fmt.Errorf("memory: automaton step requires PROVEN or DENIED verdict (got %q)", in.Transition.Verdict)
	}
	signPub, err := s.port.SigningPubKey(ctx)
	if err != nil {
		return nil, err
	}
	if err := core.VerifyAdjudicationTransition(in.Transition, hex.EncodeToString(signPub.Compressed())); err != nil {
		return nil, fmt.Errorf("memory: automaton rejected unverified verdict transition: %w", err)
	}

	sym := strings.TrimSpace(in.Symbol)
	if !strings.HasPrefix(sym, string(in.Transition.Verdict)+":") {
		return nil, fmt.Errorf("memory: symbol %q must carry verdict prefix %q", sym, string(in.Transition.Verdict)+":")
	}
	ruleIdx := -1
	for i, r := range rec.Rules {
		if r.FromState == rec.CurrentLabel && r.Symbol == sym {
			ruleIdx = i
			break
		}
	}
	if ruleIdx < 0 {
		return nil, fmt.Errorf("memory: no committed delta transition from %q on symbol %q", rec.CurrentLabel, sym)
	}

	deltaTree, finalTree, err := buildAutomatonTrees(rec.Rules, rec.FinalStates)
	if err != nil {
		return nil, err
	}
	path256, dirs8, err := deltaTree.Prove(ruleIdx)
	if err != nil {
		return nil, err
	}

	rule := rec.Rules[ruleIdx]
	fromQ := HashAutomatonStateLabel(rule.FromState)
	symDigest := HashAutomatonSymbolLabel(rule.Symbol)
	nextQ := HashAutomatonStateLabel(rule.ToState)
	prevHist, _ := hex.DecodeString(rec.HistoryRootHex)
	outHash, _ := hex.DecodeString(in.Transition.PostStateRoot)
	nextHist, err := contracts.AutomatonNextHistory(prevHist, fromQ, symDigest, nextQ, outHash)
	if err != nil {
		return nil, err
	}

	ownerPKH, _ := hex.DecodeString(rec.OwnerPKHHex)
	nextState := contracts.AutomatonState{
		OwnerPKH:    ownerPKH,
		DeltaRoot:   deltaTree.Root(),
		FinalRoot:   finalTree.Root(),
		StateQ:      nextQ,
		StepCount:   rec.StepCount + 1,
		HistoryRoot: nextHist,
		Halted:      false,
	}
	lockScript, err := contracts.EncodeAutomatonLockingScript(nextState)
	if err != nil {
		return nil, fmt.Errorf("memory: rebuild NektarAutomaton locking script: %w", err)
	}

	rec.CurrentLabel = rule.ToState
	rec.StateQHex = hex.EncodeToString(nextQ)
	rec.StepCount = nextState.StepCount
	rec.HistoryRootHex = hex.EncodeToString(nextHist)
	rec.LockingScriptHex = hex.EncodeToString(lockScript.Bytes())
	rec.UpdatedAt = time.Now().Unix()
	rec.Steps = append(rec.Steps, AutomatonStepSnapshot{
		StepNumber:       rec.StepCount,
		FromLabel:        rule.FromState,
		Symbol:           rule.Symbol,
		ToLabel:          rule.ToState,
		Verdict:          string(in.Transition.Verdict),
		TransitionID:     in.Transition.ID,
		DerivationDigest: in.Transition.DerivationDigest,
		DeltaLeafIndex:   ruleIdx,
		DeltaPathHex:     hex.EncodeToString(path256),
		DeltaDirsHex:     hex.EncodeToString(dirs8),
		NextStateQHex:    rec.StateQHex,
		NextHistoryHex:   rec.HistoryRootHex,
		Timestamp:        rec.UpdatedAt,
	})
	if err := s.db.SetJSON("automaton:"+rec.ID, rec); err != nil {
		return nil, err
	}
	return rec, nil
}

// HaltAutomaton proves the current StateQ belongs to FinalRoot (accepting set F) and seals Halted=true.
func (s *Service) HaltAutomaton(_ context.Context, id string) (*AutomatonRecord, error) {
	rec, err := s.GetAutomaton(id)
	if err != nil {
		return nil, err
	}
	if rec.Halted {
		return rec, nil
	}
	finalIdx := -1
	for i, fs := range rec.FinalStates {
		if fs == rec.CurrentLabel {
			finalIdx = i
			break
		}
	}
	if finalIdx < 0 {
		return nil, fmt.Errorf("memory: current state %q is not in accepting finalStates %v", rec.CurrentLabel, rec.FinalStates)
	}
	deltaTree, finalTree, err := buildAutomatonTrees(rec.Rules, rec.FinalStates)
	if err != nil {
		return nil, err
	}
	if _, _, err := finalTree.Prove(finalIdx); err != nil {
		return nil, err
	}
	ownerPKH, _ := hex.DecodeString(rec.OwnerPKHHex)
	curQ, _ := hex.DecodeString(rec.StateQHex)
	curHist, _ := hex.DecodeString(rec.HistoryRootHex)
	haltedState := contracts.AutomatonState{
		OwnerPKH:    ownerPKH,
		DeltaRoot:   deltaTree.Root(),
		FinalRoot:   finalTree.Root(),
		StateQ:      curQ,
		StepCount:   rec.StepCount,
		HistoryRoot: curHist,
		Halted:      true,
	}
	lockScript, err := contracts.EncodeAutomatonLockingScript(haltedState)
	if err != nil {
		return nil, err
	}
	rec.Halted = true
	rec.LockingScriptHex = hex.EncodeToString(lockScript.Bytes())
	rec.UpdatedAt = time.Now().Unix()
	if err := s.db.SetJSON("automaton:"+rec.ID, rec); err != nil {
		return nil, err
	}
	return rec, nil
}

func buildAutomatonTrees(rules []AutomatonRuleSpec, finalStates []string) (*contracts.AutomatonMerkle8, *contracts.AutomatonMerkle8, error) {
	deltaLeaves := make([][]byte, 0, len(rules))
	for _, r := range rules {
		leaf, err := contracts.AutomatonDeltaLeaf(
			HashAutomatonStateLabel(r.FromState),
			HashAutomatonSymbolLabel(r.Symbol),
			HashAutomatonStateLabel(r.ToState),
		)
		if err != nil {
			return nil, nil, err
		}
		deltaLeaves = append(deltaLeaves, leaf)
	}
	deltaTree, err := contracts.BuildAutomatonMerkle8(deltaLeaves)
	if err != nil {
		return nil, nil, err
	}
	finalLeaves := make([][]byte, 0, len(finalStates))
	for _, fs := range finalStates {
		leaf, err := contracts.AutomatonFinalLeaf(HashAutomatonStateLabel(fs))
		if err != nil {
			return nil, nil, err
		}
		finalLeaves = append(finalLeaves, leaf)
	}
	finalTree, err := contracts.BuildAutomatonMerkle8(finalLeaves)
	if err != nil {
		return nil, nil, err
	}
	return deltaTree, finalTree, nil
}
