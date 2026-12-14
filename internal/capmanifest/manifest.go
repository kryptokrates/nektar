// Package capmanifest implements BRC-179 (Signed Capability Manifest for Wallet and
// Tool-Server Method Exposure, schema "bsv-capability-manifest/v1").
//
// It is a foundational Layer-0 pure-stdlib package with zero network or private-key dependencies.
package capmanifest

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf16"
)

// Domain is the normative BRC-179 §2 domain-separation string.
const Domain = "bsv-capability-manifest/v1"

// Tier is one of the eight normative BRC-179 §5 risk tiers in canonical sensitivity order.
type Tier string

const (
	TierRead     Tier = "READ"
	TierVerify   Tier = "VERIFY"
	TierOps      Tier = "OPS"
	TierCrypto   Tier = "CRYPTO"
	TierIdentity Tier = "IDENTITY"
	TierNetwork  Tier = "NETWORK"
	TierSpend    Tier = "SPEND"
	TierAdmin    Tier = "ADMIN"
)

// CanonicalTiers lists all eight BRC-179 tiers in normative order.
var CanonicalTiers = []Tier{
	TierRead,
	TierVerify,
	TierOps,
	TierCrypto,
	TierIdentity,
	TierNetwork,
	TierSpend,
	TierAdmin,
}

// Valid reports whether t is one of the eight normative BRC-179 tiers.
func (t Tier) Valid() bool {
	switch t {
	case TierRead, TierVerify, TierOps, TierCrypto, TierIdentity, TierNetwork, TierSpend, TierAdmin:
		return true
	default:
		return false
	}
}

// DefaultEnabled implements BRC-179 §5: default_enabled(tier) iff tier in {READ, VERIFY}.
func (t Tier) DefaultEnabled() bool {
	return t == TierRead || t == TierVerify
}

// Decision is the four-valued fail-closed BRC-179 §10 decision enum.
type Decision string

const (
	DecisionAllow           Decision = "ALLOW"
	DecisionDenyUnknown     Decision = "DENY_UNKNOWN"
	DecisionDenyTierDefault Decision = "DENY_TIER_DEFAULT"
	DecisionDenyOperator    Decision = "DENY_OPERATOR"
)

// Normative BRC-179 §13 error taxonomy distinguishing structural, tamper/pin, and gate-decision failures.
var (
	ErrManifestStructural  = errors.New("brc179: manifest structural error")
	ErrManifestTampered    = errors.New("brc179: manifest fingerprint tamper mismatch")
	ErrManifestPinMismatch = errors.New("brc179: manifest fingerprint mismatches build pin")
	ErrCapabilityDenied    = errors.New("brc179: capability denied")
)

// Capability describes one exposed SDK, HTTP, or MCP method per BRC-179 §3.
// Only (ID, Tier, EffectiveEnabled()) participate in the canonical fingerprint (§7.3).
type Capability struct {
	ID          string `json:"id"`
	Product     string `json:"product"`
	Surface     string `json:"surface"`
	Method      string `json:"method"`
	Tier        Tier   `json:"tier"`
	Allow       *bool  `json:"allow"`
	Description string `json:"description"`
	GroundedIn  string `json:"grounded_in"`
}

// EffectiveEnabled resolves effective(cap) per BRC-179 §5 and §7.1.
func (c Capability) EffectiveEnabled() bool {
	if c.Allow != nil {
		return *c.Allow
	}
	return c.Tier.DefaultEnabled()
}

// Validate enforces BRC-179 §3-§5 structural invariants on a single capability row.
func (c Capability) Validate() error {
	if c.Product == "" || c.Surface == "" || c.Method == "" || c.ID == "" {
		return fmt.Errorf("%w: id, product, surface, and method are required", ErrManifestStructural)
	}
	if !isPrintableASCII(c.Product) || !isPrintableASCII(c.Surface) || !isPrintableASCII(c.Method) || !isPrintableASCII(c.ID) {
		return fmt.Errorf("%w: capability id %q contains non-printable or non-ASCII characters", ErrManifestStructural, c.ID)
	}
	wantID := c.Product + "." + c.Surface + "." + c.Method
	if c.ID != wantID {
		return fmt.Errorf("%w: capability id %q != product.surface.method (%q)", ErrManifestStructural, c.ID, wantID)
	}
	if !c.Tier.Valid() {
		return fmt.Errorf("%w: unknown tier %q on capability %q", ErrManifestStructural, c.Tier, c.ID)
	}
	return nil
}

// Manifest is a complete BRC-179 §6 capability manifest container.
type Manifest struct {
	Schema          string       `json:"schema"`
	ManifestVersion string       `json:"manifest_version"`
	Note            string       `json:"note"`
	FingerprintHex  string       `json:"fingerprint"`
	Capabilities    []Capability `json:"capabilities"`

	byID map[string]Capability
}

// NewManifest validates, deduplicates, sorts, and fingerprints a capability list.
func NewManifest(version, note string, caps []Capability) (*Manifest, error) {
	if version == "" {
		version = "0.0.0"
	}
	byID := make(map[string]Capability, len(caps))
	cloned := make([]Capability, len(caps))
	for i, c := range caps {
		if err := c.Validate(); err != nil {
			return nil, err
		}
		if _, dup := byID[c.ID]; dup {
			return nil, fmt.Errorf("%w: duplicate capability id %q", ErrManifestStructural, c.ID)
		}
		if c.Allow != nil {
			v := *c.Allow
			c.Allow = &v
		}
		byID[c.ID] = c
		cloned[i] = c
	}
	slices.SortFunc(cloned, func(a, b Capability) int {
		return strings.Compare(a.ID, b.ID)
	})
	m := &Manifest{
		Schema:          Domain,
		ManifestVersion: version,
		Note:            note,
		Capabilities:    cloned,
		byID:            byID,
	}
	m.FingerprintHex = m.Fingerprint()
	return m, nil
}

// ParseManifestJSON parses and validates a serialized BRC-179 §6/§8 manifest document,
// rejecting non-boolean `allow` values (such as `"false"`), missing required fields, schema
// mismatches, duplicate IDs, and stored-fingerprint tampering.
func ParseManifestJSON(raw []byte) (*Manifest, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("%w: invalid JSON: %w", ErrManifestStructural, err)
	}
	schemaRaw, ok := doc["schema"]
	if !ok {
		return nil, fmt.Errorf("%w: missing required field schema", ErrManifestStructural)
	}
	var schema string
	if err := json.Unmarshal(schemaRaw, &schema); err != nil || schema != Domain {
		return nil, fmt.Errorf("%w: schema %q != %q", ErrManifestStructural, schema, Domain)
	}
	capsRaw, ok := doc["capabilities"]
	if !ok {
		return nil, fmt.Errorf("%w: missing required field capabilities", ErrManifestStructural)
	}
	var capRows []json.RawMessage
	if err := json.Unmarshal(capsRaw, &capRows); err != nil {
		return nil, fmt.Errorf("%w: capabilities must be a JSON array: %w", ErrManifestStructural, err)
	}
	caps := make([]Capability, 0, len(capRows))
	for i, row := range capRows {
		c, err := parseCapabilityRow(row)
		if err != nil {
			return nil, fmt.Errorf("capabilities[%d]: %w", i, err)
		}
		caps = append(caps, c)
	}
	version := "0.0.0"
	if vRaw, has := doc["manifest_version"]; has {
		if err := json.Unmarshal(vRaw, &version); err != nil {
			return nil, fmt.Errorf("%w: invalid manifest_version: %w", ErrManifestStructural, err)
		}
	}
	note := ""
	if nRaw, has := doc["note"]; has {
		if err := json.Unmarshal(nRaw, &note); err != nil {
			return nil, fmt.Errorf("%w: invalid note: %w", ErrManifestStructural, err)
		}
	}
	m, err := NewManifest(version, note, caps)
	if err != nil {
		return nil, err
	}
	if fpRaw, has := doc["fingerprint"]; has {
		var storedFP string
		if err := json.Unmarshal(fpRaw, &storedFP); err != nil {
			return nil, fmt.Errorf("%w: invalid fingerprint field: %w", ErrManifestStructural, err)
		}
		if storedFP != "" && storedFP != m.FingerprintHex {
			return nil, fmt.Errorf("%w: stored %s != computed %s", ErrManifestTampered, storedFP, m.FingerprintHex)
		}
	}
	return m, nil
}

func parseCapabilityRow(raw json.RawMessage) (Capability, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return Capability{}, fmt.Errorf("%w: capability row must be an object: %w", ErrManifestStructural, err)
	}
	reqStr := func(name string) (string, error) {
		v, ok := fields[name]
		if !ok {
			return "", fmt.Errorf("%w: missing required field %q", ErrManifestStructural, name)
		}
		var s string
		if err := json.Unmarshal(v, &s); err != nil {
			return "", fmt.Errorf("%w: field %q must be a string", ErrManifestStructural, name)
		}
		return s, nil
	}
	optStr := func(name string) (string, error) {
		v, ok := fields[name]
		if !ok || bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			return "", nil
		}
		var s string
		if err := json.Unmarshal(v, &s); err != nil {
			return "", fmt.Errorf("%w: field %q must be a string", ErrManifestStructural, name)
		}
		return s, nil
	}
	id, err := reqStr("id")
	if err != nil {
		return Capability{}, err
	}
	product, err := reqStr("product")
	if err != nil {
		return Capability{}, err
	}
	surface, err := reqStr("surface")
	if err != nil {
		return Capability{}, err
	}
	method, err := reqStr("method")
	if err != nil {
		return Capability{}, err
	}
	tierStr, err := reqStr("tier")
	if err != nil {
		return Capability{}, err
	}
	desc, err := optStr("description")
	if err != nil {
		return Capability{}, err
	}
	grounded, err := optStr("grounded_in")
	if err != nil {
		return Capability{}, err
	}
	var allowPtr *bool
	if aRaw, has := fields["allow"]; has {
		trimmed := bytes.TrimSpace(aRaw)
		switch {
		case bytes.Equal(trimmed, []byte("null")):
			allowPtr = nil
		case bytes.Equal(trimmed, []byte("true")):
			v := true
			allowPtr = &v
		case bytes.Equal(trimmed, []byte("false")):
			v := false
			allowPtr = &v
		default:
			// BRC-179 §7.1: strictly reject strings like "false" or numbers rather than coercing!
			return Capability{}, fmt.Errorf("%w: field \"allow\" must be JSON boolean or null, got %s", ErrManifestStructural, string(trimmed))
		}
	}
	c := Capability{
		ID:          id,
		Product:     product,
		Surface:     surface,
		Method:      method,
		Tier:        Tier(tierStr),
		Allow:       allowPtr,
		Description: desc,
		GroundedIn:  grounded,
	}
	if err := c.Validate(); err != nil {
		return Capability{}, err
	}
	return c, nil
}

// CanonicalPreimage produces the exact BRC-179 §7.2 ASCII canonical JSON preimage bytes.
func (m *Manifest) CanonicalPreimage() []byte {
	sorted := make([]Capability, len(m.Capabilities))
	copy(sorted, m.Capabilities)
	slices.SortFunc(sorted, func(a, b Capability) int {
		return strings.Compare(a.ID, b.ID)
	})
	var buf bytes.Buffer
	buf.WriteString(`{"capabilities":[`)
	for i, c := range sorted {
		if i > 0 {
			buf.WriteByte(',')
		}
		buf.WriteString(`{"enabled":`)
		if c.EffectiveEnabled() {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
		buf.WriteString(`,"id":`)
		WriteCanonicalJSONString(&buf, c.ID)
		buf.WriteString(`,"tier":`)
		WriteCanonicalJSONString(&buf, string(c.Tier))
		buf.WriteByte('}')
	}
	buf.WriteString(`],"domain":`)
	WriteCanonicalJSONString(&buf, Domain)
	buf.WriteByte('}')
	return buf.Bytes()
}

// Fingerprint returns the lowercase 64-hex SHA-256 digest of CanonicalPreimage() per BRC-179 §7.2.
func (m *Manifest) Fingerprint() string {
	sum := sha256.Sum256(m.CanonicalPreimage())
	return hex.EncodeToString(sum[:])
}

// Lookup returns a declared capability by ID.
func (m *Manifest) Lookup(id string) (Capability, bool) {
	if m == nil {
		return Capability{}, false
	}
	if m.byID != nil {
		c, ok := m.byID[id]
		return c, ok
	}
	for _, c := range m.Capabilities {
		if c.ID == id {
			return c, true
		}
	}
	return Capability{}, false
}

// ApplyOverlay returns a new Manifest with explicit per-ID allow overrides applied per BRC-179 §12.
// Fails loud with ErrManifestStructural if overlay references any undeclared capability ID.
func (m *Manifest) ApplyOverlay(overlay map[string]*bool) (*Manifest, error) {
	if m == nil {
		return nil, fmt.Errorf("%w: nil manifest", ErrManifestStructural)
	}
	for id := range overlay {
		if _, ok := m.Lookup(id); !ok {
			return nil, fmt.Errorf("%w: overlay references undeclared capability id %q", ErrManifestStructural, id)
		}
	}
	next := make([]Capability, len(m.Capabilities))
	for i, c := range m.Capabilities {
		if ov, exists := overlay[c.ID]; exists {
			if ov == nil {
				c.Allow = nil
			} else {
				v := *ov
				c.Allow = &v
			}
		} else if c.Allow != nil {
			v := *c.Allow
			c.Allow = &v
		}
		next[i] = c
	}
	return NewManifest(m.ManifestVersion, m.Note, next)
}

// ExpandOverlaySelector expands a tier name ("SPEND"), product ("nektar"), or product.surface
// ("nektar.judge-mcp") selector into explicit declared capability IDs per BRC-179 §12.
func (m *Manifest) ExpandOverlaySelector(selector string) ([]string, error) {
	if m == nil {
		return nil, fmt.Errorf("%w: nil manifest", ErrManifestStructural)
	}
	sel := strings.TrimSpace(selector)
	if sel == "" {
		return nil, fmt.Errorf("%w: empty overlay selector", ErrManifestStructural)
	}
	var ids []string
	upper := Tier(strings.ToUpper(sel))
	for _, c := range m.Capabilities {
		switch {
		case upper.Valid() && c.Tier == upper:
			ids = append(ids, c.ID)
		case c.ID == sel || c.Product == sel || (c.Product+"."+c.Surface) == sel:
			ids = append(ids, c.ID)
		}
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("%w: selector %q matched zero declared capabilities", ErrManifestStructural, selector)
	}
	slices.Sort(ids)
	return ids, nil
}

// MarshalJSONDocument serializes the manifest with its recomputed fingerprint field.
func (m *Manifest) MarshalJSONDocument() ([]byte, error) {
	if m == nil {
		return nil, fmt.Errorf("%w: nil manifest", ErrManifestStructural)
	}
	cp := *m
	cp.Schema = Domain
	cp.FingerprintHex = m.Fingerprint()
	return json.MarshalIndent(cp, "", "  ")
}

// ManifestDiff summarizes trust-bearing surface changes between two manifests.
type ManifestDiff struct {
	FromFingerprint string                 `json:"fromFingerprint"`
	ToFingerprint   string                 `json:"toFingerprint"`
	Changed         bool                   `json:"changed"`
	Added           []Capability           `json:"added,omitempty"`
	Removed         []Capability           `json:"removed,omitempty"`
	Modified        []CapabilityDiffRecord `json:"modified,omitempty"`
}

// CapabilityDiffRecord describes a single capability whose tier or effective state changed.
type CapabilityDiffRecord struct {
	ID          string `json:"id"`
	FromTier    Tier   `json:"fromTier"`
	ToTier      Tier   `json:"toTier"`
	FromEnabled bool   `json:"fromEnabled"`
	ToEnabled   bool   `json:"toEnabled"`
}

// DiffManifests compares two manifests across their trust-bearing (id, tier, enabled) projections.
func DiffManifests(from, to *Manifest) ManifestDiff {
	out := ManifestDiff{
		FromFingerprint: from.Fingerprint(),
		ToFingerprint:   to.Fingerprint(),
	}
	out.Changed = out.FromFingerprint != out.ToFingerprint
	for _, c := range to.Capabilities {
		prev, ok := from.Lookup(c.ID)
		if !ok {
			out.Added = append(out.Added, c)
			continue
		}
		if prev.Tier != c.Tier || prev.EffectiveEnabled() != c.EffectiveEnabled() {
			out.Modified = append(out.Modified, CapabilityDiffRecord{
				ID:          c.ID,
				FromTier:    prev.Tier,
				ToTier:      c.Tier,
				FromEnabled: prev.EffectiveEnabled(),
				ToEnabled:   c.EffectiveEnabled(),
			})
		}
	}
	for _, prev := range from.Capabilities {
		if _, ok := to.Lookup(prev.ID); !ok {
			out.Removed = append(out.Removed, prev)
		}
	}
	return out
}

// Enforcer is the BRC-179 §9-§11 runtime fail-closed capability gate.
type Enforcer struct {
	manifest    *Manifest
	pinnedFP    string
	reviewMode  bool
	computedFP  string
}

// NewEnforcer constructs a production build-pinned BRC-179 enforcer (§9).
// Refuses to construct if manifest is nil, pinnedFingerprint is empty, or recomputed
// fingerprint does not byte-equal pinnedFingerprint.
func NewEnforcer(manifest *Manifest, pinnedFingerprint string) (*Enforcer, error) {
	if manifest == nil {
		return nil, fmt.Errorf("%w: nil manifest", ErrManifestStructural)
	}
	pin := strings.TrimSpace(pinnedFingerprint)
	if pin == "" {
		return nil, fmt.Errorf("%w: empty build pin forbidden in production enforcer", ErrManifestPinMismatch)
	}
	computed := manifest.Fingerprint()
	if computed != pin {
		return nil, fmt.Errorf("%w: manifest fingerprint %s != build pin %s", ErrManifestPinMismatch, computed, pin)
	}
	return &Enforcer{
		manifest:   manifest,
		pinnedFP:   pin,
		computedFP: computed,
	}, nil
}

// NewReviewEnforcer constructs an unpinned enforcer ONLY for dev/review/test harnesses (§9).
func NewReviewEnforcer(manifest *Manifest) (*Enforcer, error) {
	if manifest == nil {
		return nil, fmt.Errorf("%w: nil manifest", ErrManifestStructural)
	}
	return &Enforcer{
		manifest:   manifest,
		reviewMode: true,
		computedFP: manifest.Fingerprint(),
	}, nil
}

// Manifest returns the enforced manifest.
func (e *Enforcer) Manifest() *Manifest {
	if e == nil {
		return nil
	}
	return e.manifest
}

// Fingerprint returns the enforced manifest's verified SHA-256 fingerprint.
func (e *Enforcer) Fingerprint() string {
	if e == nil {
		return ""
	}
	return e.computedFP
}

// ReviewMode reports whether the enforcer was constructed without a build pin (test/review only).
func (e *Enforcer) ReviewMode() bool {
	return e != nil && e.reviewMode
}

// Decide implements the normative BRC-179 §10 fail-closed decision algorithm.
func (e *Enforcer) Decide(id string) Decision {
	if e == nil || e.manifest == nil {
		return DecisionDenyUnknown
	}
	capRec, ok := e.manifest.Lookup(id)
	if !ok {
		return DecisionDenyUnknown
	}
	if capRec.EffectiveEnabled() {
		return DecisionAllow
	}
	if capRec.Allow != nil && !*capRec.Allow {
		return DecisionDenyOperator
	}
	return DecisionDenyTierDefault
}

// Enforce implements the normative BRC-179 §11 fail-loud boundary gate.
// Returns nil iff Decide(id) == ALLOW; otherwise returns ErrCapabilityDenied with the normative reason.
func (e *Enforcer) Enforce(id string) error {
	switch e.Decide(id) {
	case DecisionAllow:
		return nil
	case DecisionDenyUnknown:
		return fmt.Errorf("%w: %s: not declared in the capability manifest (fail-closed)", ErrCapabilityDenied, id)
	case DecisionDenyTierDefault:
		return fmt.Errorf("%w: %s: disabled by default for its risk tier, operator has not enabled it", ErrCapabilityDenied, id)
	case DecisionDenyOperator:
		return fmt.Errorf("%w: %s: explicitly disabled by the operator", ErrCapabilityDenied, id)
	default:
		return fmt.Errorf("%w: %s: not declared in the capability manifest (fail-closed)", ErrCapabilityDenied, id)
	}
}

func isPrintableASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7E {
			return false
		}
	}
	return true
}

// WriteCanonicalJSONString writes a strict RFC 8259 ASCII-escaped JSON string matching both
// BRC-179 §7.2 and BRC-181 §3.3: solidus '/' and HTML chars ('<', '>', '&') are NOT escaped,
// control characters and non-ASCII runes use lowercase \uXXXX (UTF-16 surrogate pairs > U+FFFF).
func WriteCanonicalJSONString(buf *bytes.Buffer, s string) {
	buf.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			buf.WriteString(`\"`)
		case '\\':
			buf.WriteString(`\\`)
		case '\b':
			buf.WriteString(`\b`)
		case '\f':
			buf.WriteString(`\f`)
		case '\n':
			buf.WriteString(`\n`)
		case '\r':
			buf.WriteString(`\r`)
		case '\t':
			buf.WriteString(`\t`)
		default:
			if r < 0x20 || r == 0x7F {
				fmt.Fprintf(buf, `\u%04x`, r)
			} else if r <= 0x7E {
				buf.WriteByte(byte(r))
			} else if r <= 0xFFFF {
				fmt.Fprintf(buf, `\u%04x`, r)
			} else {
				r1, r2 := utf16.EncodeRune(r)
				fmt.Fprintf(buf, `\u%04x\u%04x`, r1, r2)
			}
		}
	}
	buf.WriteByte('"')
}
