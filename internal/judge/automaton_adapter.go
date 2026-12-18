package judge

import (
	"context"

	"github.com/kryptokrates/nektar/internal/automaton"
)

type (
	AutomatonRuleSpec     = automaton.RuleSpec
	DeployAutomatonInput  = automaton.DeployInput
	StepAutomatonInput    = automaton.StepInput
	AutomatonRecord       = automaton.Record
	AutomatonStepSnapshot = automaton.StepSnapshot
)

var (
	HashAutomatonStateLabel  = automaton.HashStateLabel
	HashAutomatonSymbolLabel = automaton.HashSymbolLabel
)

// AutomatonManager returns the decoupled L1 NektarAutomaton covenant manager.
func (s *Service) AutomatonManager() *automaton.Manager {
	if s == nil {
		return nil
	}
	return s.automatons
}

func (s *Service) DeployAutomaton(ctx context.Context, in DeployAutomatonInput) (*AutomatonRecord, error) {
	return s.automatons.Deploy(ctx, in)
}

func (s *Service) ListAutomatons(shard string) ([]AutomatonRecord, error) {
	return s.automatons.List(shard)
}

func (s *Service) GetAutomaton(id string) (*AutomatonRecord, error) {
	return s.automatons.Get(id)
}

func (s *Service) StepAutomatonWithVerdict(ctx context.Context, in StepAutomatonInput) (*AutomatonRecord, error) {
	return s.automatons.StepWithVerdict(ctx, in)
}

func (s *Service) HaltAutomaton(ctx context.Context, id string) (*AutomatonRecord, error) {
	return s.automatons.Halt(ctx, id)
}
