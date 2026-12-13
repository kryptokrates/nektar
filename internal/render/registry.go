package render

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/kryptokrates/nektar/internal/core"
)

// TemplateSpec defines one hash-committed, predicate-bound rendering template inside the trust boundary.
// Factual slots are filled strictly from verified core.CanonicalAssertion structs (never from LLM text).
type TemplateSpec struct {
	ID           string `json:"id"`
	Predicate    string `json:"predicate"` // exact predicate name, or "*" for generic fallback template
	Pattern      string `json:"pattern"`
	TemplateHash string `json:"templateHash"`
}

// Registry is an immutable-style hash-committed lookup table of approved predicate templates.
// Uses a zero-reflection deterministic slot expander (no text/template -> zero template injection
// surface and zero Go reflect method-table bloat in verifycore.wasm).
type Registry struct {
	byID       map[string]TemplateSpec
	defaultIDs map[string]string // predicate -> default template ID
	rootHex    string
}

var allowedTemplateSlots = map[string]bool{
	"{{.ID}}":          true,
	"{{.Subject}}":     true,
	"{{.SubjectType}}": true,
	"{{.Predicate}}":   true,
	"{{.Object}}":      true,
	"{{.ObjectType}}":  true,
	"{{.EvidenceRef}}": true,
}

// ComputeTemplateHash computes the canonical 32-byte digest committing (ID, Predicate, Pattern).
func ComputeTemplateHash(id, predicate, pattern string) string {
	return core.ToHex(core.DSHA256(core.Concat(
		core.TagRenderTemplateV1,
		core.Field([]byte(strings.TrimSpace(id))),
		core.Field([]byte(strings.ToLower(strings.TrimSpace(predicate)))),
		core.Field([]byte(pattern)),
	)))
}

// DefaultRegistry returns the canonical built-in Robot Judge template registry.
func DefaultRegistry() *Registry {
	specs := []TemplateSpec{
		{
			ID:        "en.generic.v1",
			Predicate: "*",
			Pattern:   `{{.Subject}} — {{.Predicate}}: {{.Object}}{{if .EvidenceRef}} [{{.EvidenceRef}}]{{end}}`,
		},
		{
			ID:        "en.possessive_pref.v1",
			Predicate: "favourite_phone",
			Pattern:   `{{.Subject}}'s favourite phone is the {{.Object}}.{{if .EvidenceRef}} [{{.EvidenceRef}}]{{end}}`,
		},
		{
			ID:        "en.possessive_car.v1",
			Predicate: "favourite_car",
			Pattern:   `{{.Subject}}'s favourite car is the {{.Object}}.{{if .EvidenceRef}} [{{.EvidenceRef}}]{{end}}`,
		},
		{
			ID:        "en.entity_role.v1",
			Predicate: "entity_role",
			Pattern:   `{{.Subject}} holds the role of {{.Object}}.{{if .EvidenceRef}} [{{.EvidenceRef}}]{{end}}`,
		},
		{
			ID:        "en.tx_limit.v1",
			Predicate: "tx_limit",
			Pattern:   `Transaction limit for {{.Subject}} is {{.Object}}.{{if .EvidenceRef}} [{{.EvidenceRef}}]{{end}}`,
		},
		{
			ID:        "en.payout_approved.v1",
			Predicate: "payout_approved",
			Pattern:   `Payout for {{.Subject}} is approved up to {{.Object}}.{{if .EvidenceRef}} [{{.EvidenceRef}}]{{end}}`,
		},
	}
	reg, err := NewRegistry(specs)
	if err != nil {
		panic("render: default registry invalid: " + err.Error())
	}
	return reg
}

func validateTemplatePattern(pattern string) error {
	rem := pattern
	for {
		openIdx := strings.Index(rem, "{{")
		if openIdx < 0 {
			return nil
		}
		rem = rem[openIdx:]
		closeIdx := strings.Index(rem, "}}")
		if closeIdx < 0 {
			return errors.New("unclosed template directive")
		}
		tok := rem[:closeIdx+2]
		if tok != "{{if .EvidenceRef}}" && tok != "{{end}}" && !allowedTemplateSlots[tok] {
			return fmt.Errorf("disallowed template directive %q", tok)
		}
		rem = rem[closeIdx+2:]
	}
}

func expandDeterministicPattern(pattern string, a core.CanonicalAssertion) string {
	// Resolve optional {{if .EvidenceRef}}...{{end}} blocks cleanly.
	cur := pattern
	const ifEv = "{{if .EvidenceRef}}"
	const endTok = "{{end}}"
	for {
		start := strings.Index(cur, ifEv)
		if start < 0 {
			break
		}
		end := strings.Index(cur[start+len(ifEv):], endTok)
		if end < 0 {
			break
		}
		inner := cur[start+len(ifEv) : start+len(ifEv)+end]
		repl := ""
		if strings.TrimSpace(a.EvidenceRef) != "" {
			repl = inner
		}
		cur = cur[:start] + repl + cur[start+len(ifEv)+end+len(endTok):]
	}
	replacer := strings.NewReplacer(
		"{{.ID}}", a.ID,
		"{{.Subject}}", a.Subject,
		"{{.SubjectType}}", a.SubjectType,
		"{{.Predicate}}", a.Predicate,
		"{{.Object}}", a.Object,
		"{{.ObjectType}}", a.ObjectType,
		"{{.EvidenceRef}}", a.EvidenceRef,
	)
	return replacer.Replace(cur)
}

// NewRegistry validates and hash-commits a deterministic set of predicate rendering templates.
func NewRegistry(specs []TemplateSpec) (*Registry, error) {
	if len(specs) == 0 {
		return nil, errors.New("render: registry requires at least one template")
	}
	r := &Registry{
		byID:       make(map[string]TemplateSpec, len(specs)),
		defaultIDs: make(map[string]string, len(specs)),
	}
	ids := make([]string, 0, len(specs))
	for _, raw := range specs {
		id := strings.TrimSpace(raw.ID)
		pred := strings.ToLower(strings.TrimSpace(raw.Predicate))
		if id == "" || pred == "" || strings.TrimSpace(raw.Pattern) == "" {
			return nil, fmt.Errorf("render: template %q missing id, predicate, or pattern", raw.ID)
		}
		if err := validateTemplatePattern(raw.Pattern); err != nil {
			return nil, fmt.Errorf("render: invalid template %q: %w", id, err)
		}
		spec := TemplateSpec{
			ID:           id,
			Predicate:    pred,
			Pattern:      raw.Pattern,
			TemplateHash: ComputeTemplateHash(id, pred, raw.Pattern),
		}
		r.byID[id] = spec
		if _, exists := r.defaultIDs[pred]; !exists {
			r.defaultIDs[pred] = id
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	leaves := make([][]byte, 0, len(ids))
	for _, id := range ids {
		leaves = append(leaves, core.DSHA256(core.Concat(core.TagRenderTemplateV1, core.Field([]byte(r.byID[id].TemplateHash)))))
	}
	tree, err := core.BuildTree(leaves)
	if err != nil {
		return nil, err
	}
	r.rootHex = core.ToHex(tree.Root)
	return r, nil
}

// RootHex returns the 64-hex Merkle root committing all approved templates in this registry.
func (r *Registry) RootHex() string {
	if r == nil {
		return ""
	}
	return r.rootHex
}

// Lookup returns the compiled template spec if templateID exists and is permitted for predicate.
func (r *Registry) Lookup(templateID, predicate string) (TemplateSpec, bool) {
	if r == nil {
		return TemplateSpec{}, false
	}
	spec, ok := r.byID[strings.TrimSpace(templateID)]
	if !ok {
		return TemplateSpec{}, false
	}
	normPred := strings.ToLower(strings.TrimSpace(predicate))
	if spec.Predicate != "*" && spec.Predicate != normPred {
		return TemplateSpec{}, false
	}
	return spec, true
}

// DefaultForPredicate returns the preferred template for predicate, falling back to "*".
func (r *Registry) DefaultForPredicate(predicate string) (TemplateSpec, bool) {
	if r == nil {
		return TemplateSpec{}, false
	}
	normPred := strings.ToLower(strings.TrimSpace(predicate))
	if id, ok := r.defaultIDs[normPred]; ok {
		return r.byID[id], true
	}
	if id, ok := r.defaultIDs["*"]; ok {
		return r.byID[id], true
	}
	return TemplateSpec{}, false
}

// Execute renders one verified CanonicalAssertion strictly through templateID.
func (r *Registry) Execute(templateID string, a core.CanonicalAssertion) (string, TemplateSpec, error) {
	spec, ok := r.Lookup(templateID, a.Predicate)
	if !ok {
		return "", TemplateSpec{}, fmt.Errorf("render: template %q not permitted for predicate %q", templateID, a.Predicate)
	}
	return expandDeterministicPattern(spec.Pattern, a), spec, nil
}
