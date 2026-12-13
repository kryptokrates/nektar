package memory

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/bsv-blockchain/go-sdk/script"
	"github.com/bsv-blockchain/go-sdk/transaction"
	"github.com/lightwebinc/bcommon/guard"

	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/contracts"
	"github.com/kryptokrates/nektar/internal/core"
	nwallet "github.com/kryptokrates/nektar/internal/wallet"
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
	LocalOnly    bool                `json:"localOnly,omitempty"` // skip L1 BSV broadcast only when explicitly requested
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
	TxID             string                  `json:"txid,omitempty"`
	Vout             uint32                  `json:"vout"`
	BeefHex          string                  `json:"beefHex,omitempty"`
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
	TxID             string `json:"txid,omitempty"`
	BeefHex          string `json:"beefHex,omitempty"`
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
	ownerPKH := s.resolveAnchorOwnerPKH(ctx)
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

	var txid, beefHex string
	if !in.LocalOnly && s.port != nil {
		spec := &nwallet.OutputTagSpec{
			Basket: nwallet.BasketAnchors,
			Tags:   []string{"automaton", "id:" + id},
			CustomInstructions: fmt.Sprintf(`{"v":1,"kind":"automaton","id":%q,"step":0,"stateQ":%q}`,
				id, hex.EncodeToString(state.StateQ)),
		}
		tx, beef, fee, spend, fErr := s.port.BuildFundedTxWithBasket(
			ctx,
			[]*transaction.TransactionOutput{chain.AnchorOutput(lockScript)},
			"Deploy NektarAutomaton "+id,
			[]string{"nektar", "automaton", "deploy"},
			spec,
		)
		if fErr != nil {
			if !isInsufficientFundsAnchorErr(fErr) {
				return nil, fmt.Errorf("memory: fund NektarAutomaton deploy %q: %w", id, fErr)
			}
		} else {
			txid, err = s.port.Broadcast(ctx, tx, fee, spend)
			if err != nil {
				return nil, fmt.Errorf("memory: broadcast NektarAutomaton deploy %q: %w", id, err)
			}
			settledBeef, _, _, bErr := s.finalizeAnchorBEEF(ctx, txid, beef, tx)
			if bErr == nil && len(settledBeef) > 0 {
				beefHex = hex.EncodeToString(settledBeef)
			} else if len(beef) > 0 {
				beefHex = hex.EncodeToString(beef)
			}
		}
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
		TxID:             txid,
		Vout:             0,
		BeefHex:          beefHex,
		UpdatedAt:        time.Now().Unix(),
	}
	if err := s.db.SetJSON("automaton:"+id, rec); err != nil {
		return nil, err
	}
	s.recordAutomatonID(id)
	return rec, nil
}

const automatonIndexKey = "automaton_ids:v1"

func (s *Service) recordAutomatonID(id string) {
	if s == nil || s.db == nil || id == "" {
		return
	}
	var ids []string
	_, _ = s.db.GetJSON(automatonIndexKey, &ids)
	for _, existing := range ids {
		if existing == id {
			return
		}
	}
	ids = append(ids, id)
	_ = s.db.SetJSON(automatonIndexKey, ids)
}

// ListAutomatons returns persisted L1 NektarAutomaton covenants (optionally filtered by shard), newest first.
func (s *Service) ListAutomatons(shard string) ([]AutomatonRecord, error) {
	if s == nil || s.db == nil {
		return []AutomatonRecord{}, nil
	}
	var ids []string
	if ok, err := s.db.GetJSON(automatonIndexKey, &ids); err != nil {
		return nil, err
	} else if !ok {
		return []AutomatonRecord{}, nil
	}
	sh := strings.TrimSpace(shard)
	out := make([]AutomatonRecord, 0, len(ids))
	for i := len(ids) - 1; i >= 0; i-- {
		rec, err := s.GetAutomaton(ids[i])
		if err != nil || rec == nil {
			continue
		}
		if sh != "" && rec.Shard != "" && rec.Shard != sh {
			continue
		}
		out = append(out, *rec)
	}
	return out, nil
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

	var stepTxID, stepBeefHex string
	if rec.TxID != "" && s.port != nil {
		prevTx, prevBeef, pErr := s.resolveAutomatonUTXO(rec)
		if pErr != nil {
			return nil, pErr
		}
		spec := &nwallet.OutputTagSpec{
			Basket: nwallet.BasketAnchors,
			Tags:   []string{"automaton", "id:" + rec.ID, fmt.Sprintf("step:%d", nextState.StepCount)},
			CustomInstructions: fmt.Sprintf(`{"v":1,"kind":"automaton","id":%q,"step":%d,"stateQ":%q}`,
				rec.ID, nextState.StepCount, hex.EncodeToString(nextQ)),
		}
		cRes, cErr := s.port.BuildCovenantSpendTx(ctx, chain.CovenantSpendRequest{
			InputTx:               prevTx,
			InputBEEF:             prevBeef,
			InputVout:             rec.Vout,
			Outputs:               []*transaction.TransactionOutput{chain.AnchorOutput(lockScript)},
			UnlockingScriptLength: 2000,
			FuelFromWallet:        true,
			Description:           fmt.Sprintf("Step NektarAutomaton %s #%d", rec.ID, nextState.StepCount),
			Labels:                []string{"nektar", "automaton", "step"},
			OutputSpec:            spec,
			BuildUnlock: func(spendTx *transaction.Transaction, changePKH []byte, changeSats uint64) (*script.Script, error) {
				return contracts.BuildAutomatonStepUnlock(
					ctx, spendTx, 0, prevTx.Outputs[rec.Vout],
					symDigest, nextQ, outHash, path256, dirs8,
					changePKH, changeSats, s.port.SignCovenantSighash,
				)
			},
		})
		if cErr != nil {
			return nil, fmt.Errorf("memory: NektarAutomaton.Step L1 build (%s): %w", rec.ID, cErr)
		}
		stepTxID, err = s.port.Broadcast(ctx, cRes.Tx, cRes.FeeSats, cRes.SpendSats)
		if err != nil {
			return nil, fmt.Errorf("memory: NektarAutomaton.Step L1 broadcast (%s): %w", rec.ID, err)
		}
		settledBeef, _, _, bErr := s.finalizeAnchorBEEF(ctx, stepTxID, cRes.BEEF, cRes.Tx)
		if bErr == nil && len(settledBeef) > 0 {
			stepBeefHex = hex.EncodeToString(settledBeef)
		} else if len(cRes.BEEF) > 0 {
			stepBeefHex = hex.EncodeToString(cRes.BEEF)
		}
		rec.TxID = stepTxID
		rec.Vout = 0
		rec.BeefHex = stepBeefHex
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
		TxID:             stepTxID,
		BeefHex:          stepBeefHex,
		Timestamp:        rec.UpdatedAt,
	})
	if err := s.db.SetJSON("automaton:"+rec.ID, rec); err != nil {
		return nil, err
	}
	return rec, nil
}

// HaltAutomaton proves the current StateQ belongs to FinalRoot (accepting set F) and seals Halted=true on BSV L1.
func (s *Service) HaltAutomaton(ctx context.Context, id string) (*AutomatonRecord, error) {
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
	finalPath, finalDirs, err := finalTree.Prove(finalIdx)
	if err != nil {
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
	if rec.TxID != "" && s.port != nil {
		prevTx, prevBeef, pErr := s.resolveAutomatonUTXO(rec)
		if pErr != nil {
			return nil, pErr
		}
		spec := &nwallet.OutputTagSpec{
			Basket:             nwallet.BasketAnchors,
			Tags:               []string{"automaton", "id:" + rec.ID, "halted"},
			CustomInstructions: fmt.Sprintf(`{"v":1,"kind":"automaton","id":%q,"halted":true}`, rec.ID),
		}
		cRes, cErr := s.port.BuildCovenantSpendTx(ctx, chain.CovenantSpendRequest{
			InputTx:               prevTx,
			InputBEEF:             prevBeef,
			InputVout:             rec.Vout,
			Outputs:               []*transaction.TransactionOutput{chain.AnchorOutput(lockScript)},
			UnlockingScriptLength: 1800,
			FuelFromWallet:        true,
			Description:           "Halt NektarAutomaton " + rec.ID,
			Labels:                []string{"nektar", "automaton", "halt"},
			OutputSpec:            spec,
			BuildUnlock: func(spendTx *transaction.Transaction, changePKH []byte, changeSats uint64) (*script.Script, error) {
				return contracts.BuildAutomatonHaltUnlock(
					ctx, spendTx, 0, prevTx.Outputs[rec.Vout],
					finalPath, finalDirs,
					changePKH, changeSats, s.port.SignCovenantSighash,
				)
			},
		})
		if cErr != nil {
			return nil, fmt.Errorf("memory: NektarAutomaton.Halt L1 build (%s): %w", rec.ID, cErr)
		}
		haltTxID, bErr := s.port.Broadcast(ctx, cRes.Tx, cRes.FeeSats, cRes.SpendSats)
		if bErr != nil {
			return nil, fmt.Errorf("memory: NektarAutomaton.Halt L1 broadcast (%s): %w", rec.ID, bErr)
		}
		rec.TxID = haltTxID
		rec.Vout = 0
		if settledBeef, _, _, fErr := s.finalizeAnchorBEEF(ctx, haltTxID, cRes.BEEF, cRes.Tx); fErr == nil && len(settledBeef) > 0 {
			rec.BeefHex = hex.EncodeToString(settledBeef)
		} else if len(cRes.BEEF) > 0 {
			rec.BeefHex = hex.EncodeToString(cRes.BEEF)
		}
	}
	rec.Halted = true
	rec.LockingScriptHex = hex.EncodeToString(lockScript.Bytes())
	rec.UpdatedAt = time.Now().Unix()
	if err := s.db.SetJSON("automaton:"+rec.ID, rec); err != nil {
		return nil, err
	}
	return rec, nil
}

func (s *Service) resolveAutomatonUTXO(rec *AutomatonRecord) (*transaction.Transaction, []byte, error) {
	var rawBeef []byte
	if rec.BeefHex != "" {
		rawBeef, _ = hex.DecodeString(rec.BeefHex)
		if len(rawBeef) > 0 {
			if _, parsed, _, err := guard.ParseBEEF(rawBeef, guard.DefaultBound); err == nil && parsed != nil {
				if int(rec.Vout) < len(parsed.Outputs) && parsed.Outputs[rec.Vout] != nil {
					return parsed, rawBeef, nil
				}
			}
		}
	}
	if s.port != nil && rec.TxID != "" {
		if tx := s.port.Tx(rec.TxID); tx != nil && int(rec.Vout) < len(tx.Outputs) {
			return tx, rawBeef, nil
		}
	}
	return nil, nil, fmt.Errorf("memory: prior NektarAutomaton L1 UTXO %s:%d unavailable", rec.TxID, rec.Vout)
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
