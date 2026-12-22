// Package automaton implements the decoupled L1 Rúnar NektarAutomaton finite-state covenant manager.
package automaton

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bsv-blockchain/go-sdk/script"
	"github.com/bsv-blockchain/go-sdk/transaction"
	"github.com/lightwebinc/bcommon/guard"

	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/contracts"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/memengine"
	nwallet "github.com/kryptokrates/nektar-core/wallet"
)

const automatonIndexKey = "automaton_ids:v1"

// RuleSpec defines one human-readable deterministic transition delta(FromState, Symbol) = ToState
// for the L1 Rúnar NektarAutomaton covenant (kept strictly decoupled from general Datalog proofs).
type RuleSpec struct {
	FromState string `json:"fromState"`
	Symbol    string `json:"symbol"` // e.g. "PROVEN:can_release_escrow" or "DENIED:can_release_escrow"
	ToState   string `json:"toState"`
}

// DeployInput defines a finite-state L1 NektarAutomaton covenant configuration.
type DeployInput struct {
	ID           string     `json:"id"`
	Shard        string     `json:"shard,omitempty"`
	InitialState string     `json:"initialState"`
	FinalStates  []string   `json:"finalStates"`
	Rules        []RuleSpec `json:"rules"`
	LocalOnly    bool       `json:"localOnly,omitempty"` // skip L1 BSV broadcast only when explicitly requested
}

// StepInput feeds a cryptographically verified Robot Judge verdict into an active Automaton.
type StepInput struct {
	ID         string                      `json:"id"`
	Symbol     string                      `json:"symbol"` // must match a committed rule AND bind Transition verdict
	Transition core.AdjudicationTransition `json:"transition"`
}

// Record persists the full L1 NektarAutomaton covenant state & transition history in SQLite KV.
type Record struct {
	ID               string         `json:"id"`
	Shard            string         `json:"shard,omitempty"`
	CurrentLabel     string         `json:"currentLabel"`
	FinalStates      []string       `json:"finalStates"`
	Rules            []RuleSpec     `json:"rules"`
	OwnerPKHHex      string         `json:"ownerPkhHex"`
	DeltaRootHex     string         `json:"deltaRootHex"`
	FinalRootHex     string         `json:"finalRootHex"`
	StateQHex        string         `json:"stateQHex"`
	StepCount        uint64         `json:"stepCount"`
	HistoryRootHex   string         `json:"historyRootHex"`
	Halted           bool           `json:"halted"`
	LockingScriptHex string         `json:"lockingScriptHex"`
	TxID             string         `json:"txid,omitempty"`
	Vout             uint32         `json:"vout"`
	BeefHex          string         `json:"beefHex,omitempty"`
	PendingStep      *PendingStep   `json:"pendingStep,omitempty"`
	Steps            []StepSnapshot `json:"steps,omitempty"`
	UpdatedAt        int64          `json:"updatedAt"`
}

// StepSnapshot records one verified L1 covenant transition step together with its depth-8 Merkle proof.
type StepSnapshot struct {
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

// PendingStep records an in-flight L1 NektarAutomaton transition before Broadcast completes,
// preventing silent covenant divergence on process crash.
type PendingStep struct {
	StepNumber   uint64 `json:"stepNumber"`
	FromLabel    string `json:"fromLabel"`
	Symbol       string `json:"symbol"`
	ToLabel      string `json:"toLabel"`
	TransitionID string `json:"transitionId"`
	TxID         string `json:"txid,omitempty"`
	StartedAt    int64  `json:"startedAt"`
}

// Manager manages L1 NektarAutomaton covenant lifecycles (Deploy, Step, Halt, Get, List).
type Manager struct {
	base  *memengine.Service
	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

// New constructs a Manager backed by the shared memengine substrate.
func New(base *memengine.Service) *Manager {
	return &Manager{base: base}
}

func (m *Manager) lockAutomaton(id string) func() {
	m.mu.Lock()
	if m.locks == nil {
		m.locks = make(map[string]*sync.Mutex)
	}
	mu, ok := m.locks[id]
	if !ok {
		mu = &sync.Mutex{}
		m.locks[id] = mu
	}
	m.mu.Unlock()
	mu.Lock()
	return mu.Unlock
}

// HashStateLabel deterministically maps a named state (e.g. "PENDING", "APPROVED", "SETTLED") to 32 bytes.
func HashStateLabel(label string) []byte {
	return core.DSHA256(core.Concat([]byte("nektar:automaton:state:v1"), core.Field([]byte(strings.TrimSpace(label)))))
}

// HashSymbolLabel deterministically maps a named input symbol (e.g. "PROVEN:release_escrow") to 32 bytes.
func HashSymbolLabel(symbol string) []byte {
	return core.DSHA256(core.Concat([]byte("nektar:automaton:sym:v1"), core.Field([]byte(strings.TrimSpace(symbol)))))
}

// Deploy compiles a finite-state transition table into depth-8 Rúnar NektarAutomaton Merkle trees,
// constructs the exact L1 covenant locking script, and persists the initial state in SQLite KV.
func (m *Manager) Deploy(ctx context.Context, in DeployInput) (*Record, error) {
	if m == nil || m.base == nil {
		return nil, errors.New("automaton: service unavailable")
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		return nil, errors.New("automaton: id is required")
	}
	unlock := m.lockAutomaton(id)
	defer unlock()
	if existing, gErr := m.Get(id); gErr == nil && existing != nil {
		return nil, fmt.Errorf("automaton: %q already exists (refusing to overwrite active covenant)", id)
	}
	if strings.TrimSpace(in.InitialState) == "" || len(in.Rules) == 0 || len(in.FinalStates) == 0 {
		return nil, errors.New("automaton: requires initialState, at least one rule, and at least one finalState")
	}
	deltaTree, finalTree, err := buildTrees(in.Rules, in.FinalStates)
	if err != nil {
		return nil, err
	}
	ownerPKH := m.base.ResolveAnchorOwnerPKH(ctx)
	initQ := HashStateLabel(in.InitialState)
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
		return nil, fmt.Errorf("automaton: build NektarAutomaton locking script: %w", err)
	}

	port := m.base.Chain()
	var txid, beefHex string
	if !in.LocalOnly && port != nil {
		spec := &nwallet.OutputTagSpec{
			Basket: nwallet.BasketAnchors,
			Tags:   []string{"automaton", "id:" + id},
			CustomInstructions: fmt.Sprintf(`{"v":1,"kind":"automaton","id":%q,"step":0,"stateQ":%q}`,
				id, hex.EncodeToString(state.StateQ)),
		}
		tx, beef, fee, spend, fErr := port.BuildFundedTxWithBasket(
			ctx,
			[]*transaction.TransactionOutput{chain.AnchorOutput(lockScript)},
			"Deploy NektarAutomaton "+id,
			[]string{"nektar", "automaton", "deploy"},
			spec,
		)
		if fErr != nil {
			if !memengine.IsInsufficientFundsAnchorErr(fErr) {
				return nil, fmt.Errorf("automaton: fund NektarAutomaton deploy %q: %w", id, fErr)
			}
		} else {
			txid, err = port.Broadcast(ctx, tx, fee, spend)
			if err != nil {
				return nil, fmt.Errorf("automaton: broadcast NektarAutomaton deploy %q: %w", id, err)
			}
			settledBeef, _, _, bErr := m.base.FinalizeAnchorBEEF(ctx, txid, beef, tx)
			if bErr == nil && len(settledBeef) > 0 {
				beefHex = hex.EncodeToString(settledBeef)
			} else if len(beef) > 0 {
				beefHex = hex.EncodeToString(beef)
			}
		}
	}

	rec := &Record{
		ID:               id,
		Shard:            strings.TrimSpace(in.Shard),
		CurrentLabel:     strings.TrimSpace(in.InitialState),
		FinalStates:      append([]string(nil), in.FinalStates...),
		Rules:            append([]RuleSpec(nil), in.Rules...),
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
	if err := m.base.DB().SetJSON("automaton:"+id, rec); err != nil {
		return nil, err
	}
	m.recordID(id)
	return rec, nil
}

func (m *Manager) recordID(id string) {
	if m == nil || m.base == nil || m.base.DB() == nil || id == "" {
		return
	}
	var ids []string
	_, _ = m.base.DB().GetJSON(automatonIndexKey, &ids)
	if slices.Contains(ids, id) {
		return
	}
	ids = append(ids, id)
	_ = m.base.DB().SetJSON(automatonIndexKey, ids)
}

// List returns persisted L1 NektarAutomaton covenants (optionally filtered by shard), newest first.
func (m *Manager) List(shard string) ([]Record, error) {
	if m == nil || m.base == nil || m.base.DB() == nil {
		return []Record{}, nil
	}
	var ids []string
	if ok, err := m.base.DB().GetJSON(automatonIndexKey, &ids); err != nil {
		return nil, err
	} else if !ok {
		return []Record{}, nil
	}
	sh := strings.TrimSpace(shard)
	out := make([]Record, 0, len(ids))
	for _, id := range slices.Backward(ids) {
		rec, err := m.Get(id)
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

// Get loads a persisted L1 NektarAutomaton covenant record by ID.
func (m *Manager) Get(id string) (*Record, error) {
	if m == nil || m.base == nil || m.base.DB() == nil {
		return nil, errors.New("automaton: store unavailable")
	}
	clean := strings.TrimSpace(id)
	if clean == "" {
		return nil, errors.New("automaton: id is required")
	}
	var rec Record
	if ok, err := m.base.DB().GetJSON("automaton:"+clean, &rec); err != nil {
		return nil, err
	} else if !ok {
		return nil, fmt.Errorf("automaton: %q not found", clean)
	}
	return &rec, nil
}

// StepWithVerdict verifies a signed Robot Judge AdjudicationTransition (PROVEN or DENIED),
// proves delta(q_{i-1}, sigma_i) = q_i in DeltaRoot, advances HistoryRoot and the Rúnar locking script,
// and persists the updated state atomically.
func (m *Manager) StepWithVerdict(ctx context.Context, in StepInput) (*Record, error) {
	id := strings.TrimSpace(in.ID)
	if id == "" {
		return nil, errors.New("automaton: id is required")
	}
	unlock := m.lockAutomaton(id)
	defer unlock()
	rec, err := m.Get(id)
	if err != nil {
		return nil, err
	}
	if rec.Halted {
		return nil, fmt.Errorf("automaton: %q is already halted in accepting state %q", rec.ID, rec.CurrentLabel)
	}
	if in.Transition.Verdict != core.VerdictProven && in.Transition.Verdict != core.VerdictDenied {
		return nil, fmt.Errorf("automaton: step requires PROVEN or DENIED verdict (got %q)", in.Transition.Verdict)
	}
	// Enforce shard binding when the automaton is scoped to a shard.
	if rec.Shard != "" && !strings.EqualFold(strings.TrimSpace(in.Transition.Shard), strings.TrimSpace(rec.Shard)) {
		return nil, fmt.Errorf("automaton: transition shard %q mismatches automaton shard %q", in.Transition.Shard, rec.Shard)
	}
	// Reject replayed Transition.IDs.
	txTransID := strings.TrimSpace(in.Transition.ID)
	if txTransID != "" {
		for _, prev := range rec.Steps {
			if prev.TransitionID != "" && prev.TransitionID == txTransID {
				return nil, fmt.Errorf("automaton: transition ID %q was already consumed at step #%d", txTransID, prev.StepNumber)
			}
		}
	}
	port := m.base.Chain()
	signPub, err := port.SigningPubKey(ctx)
	if err != nil {
		return nil, err
	}
	if err := core.VerifyAdjudicationTransition(in.Transition, hex.EncodeToString(signPub.Compressed())); err != nil {
		return nil, fmt.Errorf("automaton: rejected unverified verdict transition: %w", err)
	}

	sym := strings.TrimSpace(in.Symbol)
	verdictPrefix := string(in.Transition.Verdict) + ":"
	if !strings.HasPrefix(sym, verdictPrefix) {
		return nil, fmt.Errorf("automaton: symbol %q must carry verdict prefix %q", sym, verdictPrefix)
	}
	// Bind QueryAtom predicate to the symbol predicate (e.g. "PROVEN:can_release" <-> "can_release(...)").
	symPred := strings.TrimSpace(strings.TrimPrefix(sym, verdictPrefix))
	if qa := strings.TrimSpace(in.Transition.QueryAtom); qa != "" && symPred != "" {
		qaPred := qa
		if idx := strings.IndexByte(qa, '('); idx > 0 {
			qaPred = qa[:idx]
		}
		if !strings.EqualFold(strings.TrimSpace(qaPred), symPred) {
			return nil, fmt.Errorf("automaton: transition query predicate %q mismatches symbol predicate %q", qaPred, symPred)
		}
	}
	ruleIdx := -1
	for i, r := range rec.Rules {
		if r.FromState == rec.CurrentLabel && r.Symbol == sym {
			ruleIdx = i
			break
		}
	}
	if ruleIdx < 0 {
		return nil, fmt.Errorf("automaton: no committed delta transition from %q on symbol %q", rec.CurrentLabel, sym)
	}

	deltaTree, finalTree, err := buildTrees(rec.Rules, rec.FinalStates)
	if err != nil {
		return nil, err
	}
	path256, dirs8, err := deltaTree.Prove(ruleIdx)
	if err != nil {
		return nil, err
	}

	rule := rec.Rules[ruleIdx]
	fromQ := HashStateLabel(rule.FromState)
	symDigest := HashSymbolLabel(rule.Symbol)
	nextQ := HashStateLabel(rule.ToState)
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
		return nil, fmt.Errorf("automaton: rebuild NektarAutomaton locking script: %w", err)
	}

	var stepTxID, stepBeefHex string
	if rec.TxID != "" && port != nil {
		prevTx, prevBeef, pErr := m.resolveUTXO(rec)
		if pErr != nil {
			return nil, pErr
		}
		spec := &nwallet.OutputTagSpec{
			Basket: nwallet.BasketAnchors,
			Tags:   []string{"automaton", "id:" + rec.ID, fmt.Sprintf("step:%d", nextState.StepCount)},
			CustomInstructions: fmt.Sprintf(`{"v":1,"kind":"automaton","id":%q,"step":%d,"stateQ":%q}`,
				rec.ID, nextState.StepCount, hex.EncodeToString(nextQ)),
		}
		cRes, cErr := port.BuildCovenantSpendTx(ctx, chain.CovenantSpendRequest{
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
					changePKH, changeSats, port.SignCovenantSighash,
				)
			},
		})
		if cErr != nil {
			return nil, fmt.Errorf("automaton: NektarAutomaton.Step L1 build (%s): %w", rec.ID, cErr)
		}
		// Persist write-ahead pending step BEFORE broadcasting L1 tx.
		rec.PendingStep = &PendingStep{
			StepNumber:   nextState.StepCount,
			FromLabel:    rule.FromState,
			Symbol:       rule.Symbol,
			ToLabel:      rule.ToState,
			TransitionID: in.Transition.ID,
			TxID:         cRes.Tx.TxID().String(),
			StartedAt:    time.Now().Unix(),
		}
		if err := m.base.DB().SetJSON("automaton:"+rec.ID, rec); err != nil {
			return nil, fmt.Errorf("automaton: persist pending step journal (%s): %w", rec.ID, err)
		}
		stepTxID, err = port.Broadcast(ctx, cRes.Tx, cRes.FeeSats, cRes.SpendSats)
		if err != nil {
			return nil, fmt.Errorf("automaton: NektarAutomaton.Step L1 broadcast (%s): %w", rec.ID, err)
		}
		settledBeef, _, _, bErr := m.base.FinalizeAnchorBEEF(ctx, stepTxID, cRes.BEEF, cRes.Tx)
		if bErr == nil && len(settledBeef) > 0 {
			stepBeefHex = hex.EncodeToString(settledBeef)
		} else if len(cRes.BEEF) > 0 {
			stepBeefHex = hex.EncodeToString(cRes.BEEF)
		}
		rec.TxID = stepTxID
		rec.Vout = 0
		rec.BeefHex = stepBeefHex
	}

	rec.PendingStep = nil
	rec.CurrentLabel = rule.ToState
	rec.StateQHex = hex.EncodeToString(nextQ)
	rec.StepCount = nextState.StepCount
	rec.HistoryRootHex = hex.EncodeToString(nextHist)
	rec.LockingScriptHex = hex.EncodeToString(lockScript.Bytes())
	rec.UpdatedAt = time.Now().Unix()
	rec.Steps = append(rec.Steps, StepSnapshot{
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
	if err := m.base.DB().SetJSON("automaton:"+rec.ID, rec); err != nil {
		return nil, err
	}
	return rec, nil
}

// Halt proves the current StateQ belongs to FinalRoot (accepting set F) and seals Halted=true on BSV L1.
func (m *Manager) Halt(ctx context.Context, id string) (*Record, error) {
	cleanID := strings.TrimSpace(id)
	if cleanID == "" {
		return nil, errors.New("automaton: id is required")
	}
	unlock := m.lockAutomaton(cleanID)
	defer unlock()
	rec, err := m.Get(cleanID)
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
		return nil, fmt.Errorf("automaton: current state %q is not in accepting finalStates %v", rec.CurrentLabel, rec.FinalStates)
	}
	deltaTree, finalTree, err := buildTrees(rec.Rules, rec.FinalStates)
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
	port := m.base.Chain()
	if rec.TxID != "" && port != nil {
		prevTx, prevBeef, pErr := m.resolveUTXO(rec)
		if pErr != nil {
			return nil, pErr
		}
		spec := &nwallet.OutputTagSpec{
			Basket:             nwallet.BasketAnchors,
			Tags:               []string{"automaton", "id:" + rec.ID, "halted"},
			CustomInstructions: fmt.Sprintf(`{"v":1,"kind":"automaton","id":%q,"halted":true}`, rec.ID),
		}
		cRes, cErr := port.BuildCovenantSpendTx(ctx, chain.CovenantSpendRequest{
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
					changePKH, changeSats, port.SignCovenantSighash,
				)
			},
		})
		if cErr != nil {
			return nil, fmt.Errorf("automaton: NektarAutomaton.Halt L1 build (%s): %w", rec.ID, cErr)
		}
		haltTxID, bErr := port.Broadcast(ctx, cRes.Tx, cRes.FeeSats, cRes.SpendSats)
		if bErr != nil {
			return nil, fmt.Errorf("automaton: NektarAutomaton.Halt L1 broadcast (%s): %w", rec.ID, bErr)
		}
		rec.TxID = haltTxID
		rec.Vout = 0
		if settledBeef, _, _, fErr := m.base.FinalizeAnchorBEEF(ctx, haltTxID, cRes.BEEF, cRes.Tx); fErr == nil && len(settledBeef) > 0 {
			rec.BeefHex = hex.EncodeToString(settledBeef)
		} else if len(cRes.BEEF) > 0 {
			rec.BeefHex = hex.EncodeToString(cRes.BEEF)
		}
	}
	rec.Halted = true
	rec.LockingScriptHex = hex.EncodeToString(lockScript.Bytes())
	rec.UpdatedAt = time.Now().Unix()
	if err := m.base.DB().SetJSON("automaton:"+rec.ID, rec); err != nil {
		return nil, err
	}
	return rec, nil
}

func (m *Manager) resolveUTXO(rec *Record) (*transaction.Transaction, []byte, error) {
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
	port := m.base.Chain()
	if port != nil && rec.TxID != "" {
		if tx := port.Tx(rec.TxID); tx != nil && int(rec.Vout) < len(tx.Outputs) {
			return tx, rawBeef, nil
		}
	}
	return nil, nil, fmt.Errorf("automaton: prior NektarAutomaton L1 UTXO %s:%d unavailable", rec.TxID, rec.Vout)
}

func buildTrees(rules []RuleSpec, finalStates []string) (*contracts.AutomatonMerkle8, *contracts.AutomatonMerkle8, error) {
	deltaLeaves := make([][]byte, 0, len(rules))
	for _, r := range rules {
		leaf, err := contracts.AutomatonDeltaLeaf(
			HashStateLabel(r.FromState),
			HashSymbolLabel(r.Symbol),
			HashStateLabel(r.ToState),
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
		leaf, err := contracts.AutomatonFinalLeaf(HashStateLabel(fs))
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
