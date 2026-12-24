package render

import (
	"errors"
	"fmt"
	"strings"

	"github.com/kryptokrates/nektar-core/core"

	"github.com/kryptokrates/nektar-core/protocol"
)

const (
	ModeSlotCompiled          = "slot_compiled"
	ModeDeterministicFallback = "deterministic_fallback"

	SpanKindVerifiedFact = "verified_fact"
	SpanKindTransition   = "transition"
)

// PresentationPlan is an untrusted JSON layout proposed by an external LLM outside the Glass Wall.
// It may NEVER supply factual text—only reference verified AssertionIDs and approved TemplateIDs.
type PresentationPlan struct {
	Sections []PlanSection `json:"sections"`
}

// PlanSection groups ordered blocks under an optional neutral heading.
type PlanSection struct {
	Heading string      `json:"heading,omitempty"`
	Blocks  []PlanBlock `json:"blocks"`
}

// PlanBlock is either a verified assertion slot or a neutral discourse transition.
type PlanBlock struct {
	Kind        string `json:"kind"`                  // "assertion" | "transition"
	Text        string `json:"text,omitempty"`        // only when Kind == "transition"
	AssertionID string `json:"assertionId,omitempty"` // only when Kind == "assertion"
	TemplateID  string `json:"templateId,omitempty"`  // only when Kind == "assertion"
}

// CompiledSpan is one emitted presentation unit separating cryptographically proven facts
// from non-evidential transition glue so UIs and verifiers can style them distinctly.
type CompiledSpan struct {
	Kind          string `json:"kind"` // "verified_fact" | "transition"
	Text          string `json:"text"`
	AssertionID   string `json:"assertionId,omitempty"`
	AssertionHash string `json:"assertionHash,omitempty"`
	EvidenceRef   string `json:"evidenceRef,omitempty"`
	TemplateID    string `json:"templateId,omitempty"`
	TemplateHash  string `json:"templateHash,omitempty"`
}

// CompiledOutput is the deterministic, offline-verifiable rendered output of the Glass Wall compiler.
type CompiledOutput struct {
	Mode                 string         `json:"mode"` // "slot_compiled" | "deterministic_fallback"
	FallbackReason       string         `json:"fallbackReason,omitempty"`
	Spans                []CompiledSpan `json:"spans"`
	RenderedText         string         `json:"renderedText"`
	TemplateRegistryRoot string         `json:"templateRegistryRoot"`
	OutputDigest         string         `json:"outputDigest"`
	OutputDAG            *OutputDAG     `json:"outputDag,omitempty"`
}

// CompilePresentation deterministically compiles an optional untrusted LLM PresentationPlan against
// verified provenAssertions using approved templates from registry.
// Fail-safe guarantee: if plan is nil, empty, references an unverified AssertionID, selects a
// mismatched predicate template, violates temporal validity, or fails the transition guard,
// CompilePresentation IMMEDIATELY discards the plan and returns RenderDeterministic with FallbackReason.
func CompilePresentation(
	provenAssertions []protocol.CanonicalAssertion,
	plan *PresentationPlan,
	registry *Registry,
	consensusTimeMS int64,
) CompiledOutput {
	if registry == nil {
		registry = DefaultRegistry()
	}
	if plan == nil || len(plan.Sections) == 0 {
		return RenderDeterministic(provenAssertions, registry, consensusTimeMS, "no external presentation plan provided")
	}

	byID := make(map[string]protocol.CanonicalAssertion, len(provenAssertions))
	for _, raw := range provenAssertions {
		norm := protocol.NormalizeAssertion(raw)
		byID[norm.ID] = norm
	}

	spans, err := compilePlanSections(plan.Sections, byID, registry, consensusTimeMS)
	if err != nil {
		return RenderDeterministic(provenAssertions, registry, consensusTimeMS, err.Error())
	}
	return finalizeCompiledOutput(ModeSlotCompiled, "", spans, registry.RootHex())
}

func compilePlanSections(
	sections []PlanSection,
	byID map[string]protocol.CanonicalAssertion,
	registry *Registry,
	consensusTimeMS int64,
) ([]CompiledSpan, error) {
	var spans []CompiledSpan
	verifiedUsed := 0
	for _, sec := range sections {
		if h := strings.TrimSpace(sec.Heading); h != "" {
			if err := ValidateTransitionText(h); err != nil {
				return nil, fmt.Errorf("invalid section heading: %w", err)
			}
			spans = append(spans, CompiledSpan{Kind: SpanKindTransition, Text: h})
		}
		for _, blk := range sec.Blocks {
			span, isFact, err := compileOneBlock(blk, byID, registry, consensusTimeMS)
			if err != nil {
				return nil, err
			}
			if isFact {
				verifiedUsed++
			}
			spans = append(spans, span)
		}
	}
	if len(byID) > 0 && verifiedUsed == 0 {
		return nil, errors.New("presentation plan omitted all verified assertions")
	}
	return spans, nil
}

func compileOneBlock(
	blk PlanBlock,
	byID map[string]protocol.CanonicalAssertion,
	registry *Registry,
	consensusTimeMS int64,
) (CompiledSpan, bool, error) {
	switch strings.ToLower(strings.TrimSpace(blk.Kind)) {
	case "transition":
		if err := ValidateTransitionText(blk.Text); err != nil {
			return CompiledSpan{}, false, err
		}
		return CompiledSpan{Kind: SpanKindTransition, Text: strings.TrimSpace(blk.Text)}, false, nil
	case "assertion":
		a, ok := byID[strings.TrimSpace(blk.AssertionID)]
		if !ok {
			return CompiledSpan{}, false, fmt.Errorf("unknown or unverified assertionId %q", blk.AssertionID)
		}
		if err := ValidateAssertionTemporalWindow(a, consensusTimeMS); err != nil {
			return CompiledSpan{}, false, err
		}
		tmplID := strings.TrimSpace(blk.TemplateID)
		if tmplID == "" {
			def, okDef := registry.DefaultForAssertion(a)
			if !okDef {
				return CompiledSpan{}, false, fmt.Errorf("no approved template for predicate %q", a.Predicate)
			}
			tmplID = def.ID
		}
		rendered, spec, err := registry.Execute(tmplID, a)
		if err != nil {
			return CompiledSpan{}, false, err
		}
		return CompiledSpan{
			Kind:          SpanKindVerifiedFact,
			Text:          rendered,
			AssertionID:   a.ID,
			AssertionHash: a.AssertionHash,
			EvidenceRef:   a.EvidenceRef,
			TemplateID:    spec.ID,
			TemplateHash:  spec.TemplateHash,
		}, true, nil
	default:
		return CompiledSpan{}, false, fmt.Errorf("unsupported presentation block kind %q", blk.Kind)
	}
}

// RenderDeterministic compiles provenAssertions strictly using default approved templates with zero
// untrusted LLM glue. Guaranteed 100% deterministic and hallucination-free.
func RenderDeterministic(
	provenAssertions []protocol.CanonicalAssertion,
	registry *Registry,
	consensusTimeMS int64,
	fallbackReason string,
) CompiledOutput {
	if registry == nil {
		registry = DefaultRegistry()
	}
	spans := make([]CompiledSpan, 0, len(provenAssertions))
	for _, raw := range provenAssertions {
		a := protocol.NormalizeAssertion(raw)
		if err := ValidateAssertionTemporalWindow(a, consensusTimeMS); err != nil {
			continue
		}
		spec, ok := registry.DefaultForAssertion(a)
		if !ok {
			continue
		}
		text, usedSpec, err := registry.Execute(spec.ID, a)
		if err != nil {
			continue
		}
		spans = append(spans, CompiledSpan{
			Kind:          SpanKindVerifiedFact,
			Text:          text,
			AssertionID:   a.ID,
			AssertionHash: a.AssertionHash,
			EvidenceRef:   a.EvidenceRef,
			TemplateID:    usedSpec.ID,
			TemplateHash:  usedSpec.TemplateHash,
		})
	}
	return finalizeCompiledOutput(ModeDeterministicFallback, strings.TrimSpace(fallbackReason), spans, registry.RootHex())
}

func finalizeCompiledOutput(mode, fallbackReason string, spans []CompiledSpan, registryRoot string) CompiledOutput {
	lines := make([]string, 0, len(spans))
	for _, sp := range spans {
		lines = append(lines, sp.Text)
	}
	out := CompiledOutput{
		Mode:                 mode,
		FallbackReason:       fallbackReason,
		Spans:                spans,
		RenderedText:         strings.Join(lines, "\n"),
		TemplateRegistryRoot: registryRoot,
	}
	out.OutputDigest = ComputeCompiledOutputDigest(out)
	return out
}

// ComputeCompiledOutputDigest computes the canonical 32-byte digest of a CompiledOutput.
func ComputeCompiledOutputDigest(out CompiledOutput) string {
	out.OutputDigest = ""
	if out.OutputDAG != nil {
		dagCopy := *out.OutputDAG
		dagCopy.SignerPub = ""
		dagCopy.SignatureHex = ""
		out.OutputDAG = &dagCopy
	}
	raw, err := core.CanonicalJSON(out)
	if err != nil {
		return ""
	}
	return core.ToHex(core.DSHA256(core.Concat(core.TagRenderTemplateV1, raw)))
}

// VerifyCompiledOutput offline-verifies every span in a CompiledOutput against provenAssertions
// and the approved template registry (used inside verifycore).
func VerifyCompiledOutput(out CompiledOutput, provenAssertions []protocol.CanonicalAssertion, registry *Registry) error {
	if registry == nil {
		registry = DefaultRegistry()
	}
	if !strings.EqualFold(out.TemplateRegistryRoot, registry.RootHex()) {
		return fmt.Errorf("render: templateRegistryRoot mismatch (got %s, want %s)", out.TemplateRegistryRoot, registry.RootHex())
	}
	wantDigest := ComputeCompiledOutputDigest(out)
	if !strings.EqualFold(wantDigest, strings.TrimSpace(out.OutputDigest)) {
		return errors.New("render: outputDigest mismatch (tampered compiled spans)")
	}
	byID := make(map[string]protocol.CanonicalAssertion, len(provenAssertions))
	for _, raw := range provenAssertions {
		norm := protocol.NormalizeAssertion(raw)
		byID[norm.ID] = norm
	}
	lines := make([]string, 0, len(out.Spans))
	for i, sp := range out.Spans {
		lines = append(lines, sp.Text)
		switch sp.Kind {
		case SpanKindTransition:
			if err := ValidateTransitionText(sp.Text); err != nil {
				return fmt.Errorf("render: span[%d] transition invalid: %w", i, err)
			}
		case SpanKindVerifiedFact:
			a, ok := byID[sp.AssertionID]
			if !ok {
				return fmt.Errorf("render: span[%d] references unverified assertionId %q", i, sp.AssertionID)
			}
			if !strings.EqualFold(a.AssertionHash, sp.AssertionHash) {
				return fmt.Errorf("render: span[%d] assertionHash mismatch", i)
			}
			wantText, spec, err := registry.Execute(sp.TemplateID, a)
			if err != nil {
				return fmt.Errorf("render: span[%d]: %w", i, err)
			}
			if !strings.EqualFold(spec.TemplateHash, sp.TemplateHash) {
				return fmt.Errorf("render: span[%d] templateHash mismatch", i)
			}
			if sp.Text != wantText {
				return fmt.Errorf("render: span[%d] rendered text tampered (got %q, want %q)", i, sp.Text, wantText)
			}
		default:
			return fmt.Errorf("render: span[%d] unknown kind %q", i, sp.Kind)
		}
	}
	if out.RenderedText != strings.Join(lines, "\n") {
		return errors.New("render: renderedText mismatches span concatenation")
	}
	if out.OutputDAG != nil {
		if err := VerifyOutputDAG(out.OutputDAG, nil, out.OutputDigest); err != nil {
			return err
		}
	}
	return nil
}
