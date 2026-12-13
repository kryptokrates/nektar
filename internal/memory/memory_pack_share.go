package memory

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/kryptokrates/nektar/internal/memrepo"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/store"
)

// PackInput configures ExportPack (`nektar share <space>`, dashboard "Export Space").
type PackInput struct {
	Space  string
	Branch string
	// Format selects the portable output format: "zip" (default Open Memory Archive) or "md" (flat Markdown).
	Format string
	// Vault wraps the exported .zip in a BRC-42 + AES-256-GCM encrypted vault envelope for this device.
	Vault bool
	// IncludeFlagged keeps notes where the scrubber detected personal data (emails, phone numbers,
	// IBANs, local paths, private IPs). Default false: flagged notes are excluded, never rewritten.
	IncludeFlagged bool
	// WithTraces includes non-Locked ClassTrace execution transitions alongside Notes. Default false.
	WithTraces bool
	// DryRun computes the preview without encoding or storing the Archive.
	DryRun bool
}

// PackNote identifies one note in a Pack preview.
type PackNote struct {
	Seq     int64  `json:"seq"`
	Path    string `json:"path,omitempty"`
	Snippet string `json:"snippet,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// PackResult is the preview (and, unless DryRun, the encoded Space Archive) for one Space.
type PackResult struct {
	Space           string     `json:"space"`
	Format          string     `json:"format,omitempty"`   // "zip" | "md"
	Filename        string     `json:"filename,omitempty"` // suggested download filename (e.g. "personal.zip")
	Included        []PackNote `json:"included"`
	IncludedTraces  int        `json:"includedTraces,omitempty"`
	ExcludedTraces  int        `json:"excludedTraces,omitempty"`
	ExcludedLocked  int        `json:"excludedLocked"`
	ExcludedSecrets []PackNote `json:"excludedSecrets,omitempty"`
	ExcludedPII     []PackNote `json:"excludedPii,omitempty"`
	IncludedPII     []PackNote `json:"includedPii,omitempty"`
	SizeBytes       int        `json:"sizeBytes,omitempty"`
	HeadCommit      string     `json:"headCommit,omitempty"`
	DryRun          bool       `json:"dryRun,omitempty"`
	TruthNote       string     `json:"truthNote"`
}

// packPrincipal reads every non-Locked note (levels below LockedNoteLevel); Locked notes never leave.
func packPrincipal() policy.Principal {
	return policy.Principal{Type: "Agent", ID: "memory-pack", Level: LockedNoteLevel - 1}
}

// ExportPack builds a shareable, offline-verifiable `.nkt` Memory Pack from one Space.
//
// Disclosure model (same as ExportShareableSubscriptionCapsule): each included private note is
// unsealed into plaintext Data while its anchored Ciphertext, HDP, Leaf and Provenance are preserved
// byte-for-byte, so recipients verify HDP(Data, Provenance) and the Merkle inclusion of the original
// leaf. Plaintext is never mutated: notes containing hard secrets are always excluded, notes with
// personal data are excluded unless IncludeFlagged, and the blobs of excluded notes become
// hash-preserving redacted stubs so their text cannot leak through the Git tree.
func (s *Service) ExportPack(ctx context.Context, in PackInput) (*PackResult, []byte, error) {
	space := strings.TrimSpace(in.Space)
	if err := ValidateShardName(space, false); err != nil {
		return nil, nil, err
	}
	p := packPrincipal()
	capObj, err := s.buildMemoryCapsule(ctx, space, in.Branch, "", p, true)
	if err != nil {
		return nil, nil, err
	}
	fmtKind := strings.ToLower(strings.TrimSpace(in.Format))
	if fmtKind == "" {
		fmtKind = "zip"
	}
	if fmtKind != "zip" && fmtKind != "md" {
		return nil, nil, fmt.Errorf("unsupported export format %q (expected zip or md)", fmtKind)
	}
	safeName := strings.ReplaceAll(space, "/", "-")
	filename := safeName + ".zip"
	if fmtKind == "md" {
		filename = safeName + ".md"
	} else if in.Vault {
		filename = safeName + "-vault.zip"
	}
	res := &PackResult{Space: space, Format: fmtKind, Filename: filename, HeadCommit: capObj.HeadCommit, DryRun: in.DryRun, TruthNote: packTruthNote}
	res.ExcludedLocked = s.countLockedNotes(space)

	openOpts := openPlaintextOpts{principal: p, disallowBorg: true}
	kept := capObj.Fragments[:0]
	excludedPaths := map[string]bool{}
	keptPaths := map[string]bool{}
	for i := range capObj.Fragments {
		f := capObj.Fragments[i]
		if f.Forgotten {
			kept = append(kept, f)
			continue
		}
		isTrace := strings.EqualFold(strings.TrimSpace(f.RecordClass), "trace")
		if isTrace && !in.WithTraces {
			res.ExcludedTraces++
			continue
		}
		treePath := fragmentTreePath(f.Path, f.Seq)
		if !s.preparePackFragment(ctx, &f, openOpts) {
			if !isTrace {
				excludedPaths[treePath] = true
			}
			continue
		}
		if isTrace {
			if !classifyPackTrace(&f, in.IncludeFlagged, res) {
				continue
			}
			kept = append(kept, f)
			continue
		}
		if !classifyPackNote(&f, in.IncludeFlagged, res) {
			excludedPaths[treePath] = true
			continue
		}
		keptPaths[treePath] = true
		kept = append(kept, f)
	}
	capObj.Fragments = kept
	redactExcludedPackBlobs(capObj, excludedPaths, keptPaths)

	// Defence in depth: the final outbound object must carry no readable hard secret.
	if scanErr := scanOutboundCapsule(space, capObj).errIfSecrets(); scanErr != nil {
		return nil, nil, scanErr
	}
	if in.DryRun {
		return res, nil, nil
	}
	if fmtKind == "md" {
		raw, mErr := memrepo.WriteFlatMarkdown(capObj, s.objects)
		if mErr != nil {
			return nil, nil, mErr
		}
		res.SizeBytes = len(raw)
		return res, raw, nil
	}
	var buf bytes.Buffer
	exportCfg := &CapsuleExportOpts{SelfContained: true, SignExport: true, Principal: &p, DisallowBorg: true}
	if in.Vault {
		exportCfg.WrapDEK = s.SelfWrapCapsuleDEK(ctx)
		exportCfg.RecipientPubHex = s.Chain().IdentityPubHex()
	}
	encOpts := s.capsuleEncodeOpts(ctx, exportCfg)
	if err := memrepo.WriteSpaceArchive(&buf, capObj, encOpts); err != nil {
		return nil, nil, err
	}
	res.SizeBytes = buf.Len()
	return res, buf.Bytes(), nil
}

const packTruthNote = "This Space archive proves these notes were recorded and not changed since. It does not prove they are true."

// preparePackFragment decides whether a note may enter a Pack at all and, for private notes, unseals
// its plaintext (preserving Ciphertext/HDP/Leaf/Provenance byte-for-byte). Returns false to exclude.
func (s *Service) preparePackFragment(ctx context.Context, f *store.FragmentRecord, openOpts openPlaintextOpts) bool {
	if f.Tainted && !f.Distilled {
		return false // never re-share another party's imported, undistilled notes
	}
	if f.Level >= LockedNoteLevel {
		return false // Locked notes never leave this computer
	}
	if f.LatticeEpoch > 0 && len(f.Data) == 0 {
		plain, ok := s.openFragmentPlaintext(ctx, *f, openOpts)
		if !ok || len(plain) == 0 {
			return false
		}
		f.Data = plain
		f.KeyedMeta = nil
		f.LatticeEpoch = 0
	}
	return true
}

// classifyPackNote scrubs a note's plaintext and records it in res. Hard secrets are always excluded;
// personal data is excluded unless includeFlagged. Plaintext is never modified. Returns false to exclude.
func classifyPackNote(f *store.FragmentRecord, includeFlagged bool, res *PackResult) bool {
	note := PackNote{Seq: f.Seq, Path: f.Path, Snippet: packSnippet(f.Data)}
	if utf8.Valid(f.Data) {
		sr := policy.Scrub(string(f.Data))
		switch {
		case sr.Verdict == policy.ScrubBlocked || len(sr.BlockedRules) > 0:
			note.Reason = strings.Join(sr.BlockedRules, ",")
			res.ExcludedSecrets = append(res.ExcludedSecrets, note)
			return false
		case sr.Verdict == policy.ScrubRedacted || len(sr.Redactions) > 0:
			note.Reason = strings.Join(sr.Redactions, ",")
			if !includeFlagged {
				res.ExcludedPII = append(res.ExcludedPII, note)
				return false
			}
			res.IncludedPII = append(res.IncludedPII, note)
		}
	}
	note.Reason = ""
	res.Included = append(res.Included, note)
	return true
}

func classifyPackTrace(f *store.FragmentRecord, includeFlagged bool, res *PackResult) bool {
	ct, err := decodeTraceForPack(f.Data)
	if err != nil {
		res.ExcludedTraces++
		return false
	}
	traceText := strings.TrimSpace(strings.Join(append([]string{ct.Summary, ct.ToolName, ct.Client}, ct.DerivedFromIDs...), "\n"))
	if traceText != "" {
		sr := policy.Scrub(traceText)
		if sr.Verdict == policy.ScrubBlocked || len(sr.BlockedRules) > 0 {
			res.ExcludedTraces++
			return false
		}
		if (sr.Verdict == policy.ScrubRedacted || len(sr.Redactions) > 0) && !includeFlagged {
			res.ExcludedTraces++
			return false
		}
	}
	res.IncludedTraces++
	return true
}

func fragmentTreePath(rawPath string, seq int64) string {
	p := strings.TrimSpace(rawPath)
	if p == "" {
		p = fmt.Sprintf("fragments/%06d.md", seq)
	}
	if np, err := memrepo.NormalizePath(p); err == nil && np != "" {
		return np
	}
	return p
}

// redactExcludedPackBlobs turns tree blobs that belong only to excluded notes into hash-preserving
// redacted stubs (commits and tree hashes still verify offline; the excluded text is not shipped).
func redactExcludedPackBlobs(capObj *memrepo.MemoryCapsule, excluded, kept map[string]bool) {
	if capObj == nil || len(excluded) == 0 {
		return
	}
	keepHashes := map[string]bool{}
	redactHashes := map[string]bool{}
	for _, cm := range capObj.Commits {
		entries, err := memrepo.FlattenTreeFromMap(cm.TreeHash, capObj.Trees)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.BlobHash == "" {
				continue
			}
			p, nErr := memrepo.NormalizePath(e.Path)
			if nErr != nil {
				continue
			}
			if kept[p] {
				keepHashes[e.BlobHash] = true
			} else if excluded[p] {
				redactHashes[e.BlobHash] = true
			}
		}
	}
	for bh := range redactHashes {
		if keepHashes[bh] {
			continue
		}
		if b, ok := capObj.Blobs[bh]; ok && !b.Redacted {
			capObj.Blobs[bh] = b.ToRedactedStub()
		}
	}
}

func (s *Service) countLockedNotes(space string) int {
	frags, err := s.db.ListFragments(space)
	if err != nil {
		return 0
	}
	n := 0
	for i := range frags {
		if !frags[i].Forgotten && frags[i].Level >= LockedNoteLevel {
			n++
		}
	}
	return n
}

func packSnippet(b []byte) string {
	if !utf8.Valid(b) {
		return ""
	}
	s := strings.Join(strings.Fields(string(b)), " ")
	r := []rune(s)
	if len(r) > 60 {
		return string(r[:60]) + "…"
	}
	return s
}
