package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/archive"
	"github.com/kryptokrates/nektar-core/receipt"
)

const (
	ghPRMarkerStart = "<!-- nektar-verified-work:start -->"
	ghPRMarkerEnd   = "<!-- nektar-verified-work:end -->"
)

var (
	reStandalonePRArchive  = regexp.MustCompile(`<!--\s*nektar-proof-archive:([A-Za-z0-9_-]+)\s*-->`)
	reStandalonePRVisHash  = regexp.MustCompile(`<!--\s*nektar-pr-visible-sha256:([0-9a-fA-F]{64})\s*-->`)
	reStandalonePRZipSHA   = regexp.MustCompile("Archive SHA-256:\\*\\*\\s*`([0-9a-fA-F]{64})`")
)

type standalonePRVerifyReport struct {
	OK            bool                         `json:"ok"`
	Skipped       bool                         `json:"skipped,omitempty"`
	Kind          string                       `json:"kind"`
	Verdict       string                       `json:"verdict"`
	Reason        string                       `json:"reason,omitempty"`
	SignerPub     string                       `json:"signerPub,omitempty"`
	VisibleSHA256 string                       `json:"visibleSha256,omitempty"`
	ArchiveSHA256 string                       `json:"archiveSha256,omitempty"`
	ArchiveReport *archive.ArchiveVerifyReport `json:"archiveReport,omitempty"`
	TruthNote     string                       `json:"truthNote"`
}

func cmdPR(args []string) error {
	if len(args) > 0 && isHelpArg(args[0]) {
		printUnifiedPRUsage()
		return nil
	}
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		switch strings.ToLower(strings.TrimSpace(args[0])) {
		case "verify":
			return cmdPRVerifyStandalone(args[1:])
		case "init-ci":
			return cmdPRInitCI(args[1:])
		case "attach":
			return cmdPRAttachBridge(args[1:])
		}
	}
	return cmdPRAttachBridge(args)
}

func printUnifiedPRUsage() {
	fmt.Println(`Usage:
  nektar pr [attach] [flags] [pr-number|url]   Attach/update Verified Agent Work Proof on a GitHub PR
  nektar pr --md                               Print the signed GitHub PR Markdown block (offline)
  nektar pr --copy                             Copy the signed GitHub PR Markdown block to clipboard
  nektar pr verify [flags] [pr|url|file.md|-]  Verify a GitHub PR's embedded Work Proof 100% offline
  nektar pr init-ci [--strict]                 Generate .github/workflows/nektar-proof.yml for PR CI checks`)
}

func cmdPRAttachBridge(args []string) error {
	if len(args) > 0 && isHelpArg(args[0]) {
		printUnifiedPRUsage()
		return nil
	}
	return delegateToMemoryCompanion("pr", "Attach, preview (--md), or copy (--copy) a secret-safe Verified Agent Work Proof for GitHub Pull Requests.", args)
}

func computeStandaloneVisiblePRHash(visibleMD string) string {
	norm := strings.ReplaceAll(strings.TrimSpace(visibleMD), "\r\n", "\n")
	var lines []string
	for line := range strings.SplitSeq(norm, "\n") {
		lines = append(lines, strings.TrimSpace(line))
	}
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}

func extractStandaloneVisiblePRSection(block string) string {
	inner := strings.TrimSpace(block)
	inner = strings.TrimPrefix(inner, ghPRMarkerStart)
	inner = strings.TrimSuffix(inner, ghPRMarkerEnd)
	inner = strings.TrimSpace(inner)
	if idx := strings.Index(inner, "<details>"); idx >= 0 {
		inner = inner[:idx]
	}
	return strings.TrimSpace(inner)
}

func extractSignedVisibleHashFromPRZip(zipBytes []byte) string {
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		return ""
	}
	for _, f := range zr.File {
		if !strings.HasSuffix(strings.ToLower(f.Name), ".md") || f.UncompressedSize64 > 2<<20 {
			continue
		}
		rc, oErr := f.Open()
		if oErr != nil {
			continue
		}
		raw, _ := io.ReadAll(io.LimitReader(rc, 2<<20))
		_ = rc.Close()
		if m := reStandalonePRVisHash.FindSubmatch(raw); len(m) == 2 {
			return strings.ToLower(string(m[1]))
		}
	}
	return ""
}

func verifyGitHubPRProofStandalone(ctx context.Context, markdownText string) (*standalonePRVerifyReport, error) {
	norm := strings.ReplaceAll(markdownText, "\r\n", "\n")
	startIdx := strings.Index(norm, ghPRMarkerStart)
	endIdx := strings.Index(norm, ghPRMarkerEnd)
	if startIdx < 0 || endIdx <= startIdx {
		return nil, errors.New("no <!-- nektar-verified-work:start --> block found in PR text")
	}
	block := norm[startIdx : endIdx+len(ghPRMarkerEnd)]

	m := reStandalonePRArchive.FindStringSubmatch(block)
	if len(m) != 2 {
		return nil, errors.New("missing <!-- nektar-proof-archive:... --> payload inside PR block")
	}
	return evaluateStandalonePRProofPayload(ctx, block, m[1]), nil
}

func evaluateStandalonePRProofPayload(ctx context.Context, block, archiveB64URL string) *standalonePRVerifyReport {
	zipBytes, err := base64.RawURLEncoding.DecodeString(archiveB64URL)
	if err != nil || len(zipBytes) < 4 {
		return &standalonePRVerifyReport{
			OK:        false,
			Kind:      "pr_proof",
			Verdict:   "red",
			Reason:    "corrupted or invalid base64url proof archive in PR block",
			TruthNote: receipt.TruthNote,
		}
	}

	zSum := sha256.Sum256(zipBytes)
	actualZipHex := hex.EncodeToString(zSum[:])
	if hm := reStandalonePRZipSHA.FindStringSubmatch(block); len(hm) == 2 {
		if !strings.EqualFold(actualZipHex, hm[1]) {
			return &standalonePRVerifyReport{
				OK:            false,
				Kind:          "pr_proof",
				Verdict:       "red",
				Reason:        fmt.Sprintf("embedded proof archive bytes do not match declared Archive SHA-256 (got %s, want %s)", actualZipHex[:12], strings.ToLower(hm[1][:12])),
				ArchiveSHA256: actualZipHex,
				TruthNote:     receipt.TruthNote,
			}
		}
	}

	rep, vErr := archive.VerifySpaceArchive(ctx, zipBytes, archive.ArchiveVerifyOptions{
		OfflineStructural: true,
		RequireSignature:  true,
	})
	if vErr != nil || rep == nil || !rep.OK {
		reason := "archive signature or content hash verification failed"
		if vErr != nil {
			reason = vErr.Error()
		} else if rep != nil && rep.Reason != "" {
			reason = rep.Reason
		}
		return &standalonePRVerifyReport{
			OK:            false,
			Kind:          "pr_proof",
			Verdict:       "red",
			Reason:        reason,
			ArchiveSHA256: actualZipHex,
			ArchiveReport: rep,
			TruthNote:     receipt.TruthNote,
		}
	}

	if fErr := verifySpaceArchiveTrajectoryFaithfulness(zipBytes, rep); fErr != nil {
		return &standalonePRVerifyReport{
			OK:            false,
			Kind:          "pr_proof",
			Verdict:       "red",
			Reason:        fErr.Error(),
			ArchiveSHA256: actualZipHex,
			ArchiveReport: rep,
			TruthNote:     receipt.TruthNote,
		}
	}

	signedVisHash := extractSignedVisibleHashFromPRZip(zipBytes)
	if signedVisHash == "" {
		return &standalonePRVerifyReport{
			OK:            false,
			Kind:          "pr_proof",
			Verdict:       "red",
			Reason:        "signed archive missing visible PR summary table hash commitment",
			ArchiveSHA256: actualZipHex,
			ArchiveReport: rep,
			TruthNote:     receipt.TruthNote,
		}
	}
	actualVisHash := computeStandaloneVisiblePRHash(extractStandaloneVisiblePRSection(block))
	if !strings.EqualFold(actualVisHash, signedVisHash) {
		return &standalonePRVerifyReport{
			OK:            false,
			Kind:          "pr_proof",
			Verdict:       "red",
			Reason:        fmt.Sprintf("visible PR summary table tampered after signing (got sha256:%s, signed sha256:%s)", actualVisHash[:12], signedVisHash[:12]),
			VisibleSHA256: actualVisHash,
			ArchiveSHA256: actualZipHex,
			ArchiveReport: rep,
			TruthNote:     receipt.TruthNote,
		}
	}

	return &standalonePRVerifyReport{
		OK:            true,
		Kind:          "pr_proof",
		Verdict:       "green",
		Reason:        "Verified secp256k1 signature, archive integrity, and visible PR summary table binding",
		SignerPub:     rep.SignerPub,
		VisibleSHA256: actualVisHash,
		ArchiveSHA256: actualZipHex,
		ArchiveReport: rep,
		TruthNote:     receipt.TruthNote,
	}
}

func cmdPRVerifyStandalone(args []string) error {
	fs := flag.NewFlagSet("pr verify", flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), `Usage: nektar pr verify [-json] [-allow-missing] [pr-number|url|file.md|-]

Cryptographically verify a GitHub Pull Request's embedded Nektar Agent Work Proof 100%% offline
(checks secp256k1 signature, whole-archive SHA-256, and visible PR Markdown table integrity).

Flags:
`)
		fs.PrintDefaults()
	}
	asJSON := fs.Bool("json", false, "Emit machine-readable JSON")
	allowMissing := fs.Bool("allow-missing", false, "Exit 0 if PR contains no Nektar work proof block (for mixed human/AI repos)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	target := ""
	if fs.NArg() > 0 {
		target = strings.TrimSpace(fs.Arg(0))
	}

	var md string
	switch {
	case target == "-":
		raw, err := io.ReadAll(io.LimitReader(os.Stdin, 8<<20))
		if err != nil {
			return err
		}
		md = string(raw)
	case target != "" && isExistingRegularFile(target):
		cleanPath := filepath.Clean(target)
		raw, err := os.ReadFile(cleanPath) //nolint:gosec // explicit user-supplied file argument for offline verification
		if err != nil {
			return err
		}
		md = string(raw)
	default:
		ghCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		vArgs := []string{"pr", "view"}
		if target != "" {
			vArgs = append(vArgs, target)
		}
		vArgs = append(vArgs, "--json", "body", "-q", ".body")
		out, err := exec.CommandContext(ghCtx, "gh", vArgs...).CombinedOutput() //nolint:gosec // invokes standard GitHub CLI with read-only `pr view`
		if err != nil {
			return fmt.Errorf("fetch PR body via `gh pr view`: %w (%s)", err, strings.TrimSpace(string(out)))
		}
		md = string(out)
	}

	if *allowMissing && !strings.Contains(md, ghPRMarkerStart) {
		rep := standalonePRVerifyReport{
			OK:        true,
			Skipped:   true,
			Kind:      "pr_proof",
			Verdict:   "skipped",
			Reason:    "no Nektar work proof block present on PR (allowed by -allow-missing)",
			TruthNote: receipt.TruthNote,
		}
		if *asJSON {
			return printJSON(rep)
		}
		fmt.Println("✓ No Nektar work proof block on PR (passed with --allow-missing).")
		return nil
	}

	rep, err := verifyGitHubPRProofStandalone(context.Background(), md)
	if err != nil {
		if *asJSON {
			_ = printJSON(standalonePRVerifyReport{
				OK:        false,
				Kind:      "pr_proof",
				Verdict:   "red",
				Reason:    err.Error(),
				TruthNote: receipt.TruthNote,
			})
		}
		return err
	}
	if *asJSON {
		if pErr := printJSON(rep); pErr != nil {
			return pErr
		}
		if !rep.OK {
			return cliExitError{Code: 1, Silent: true}
		}
		return nil
	}
	if !rep.OK {
		return fmt.Errorf("PR Work Proof FAILED verification: %s", rep.Reason)
	}
	fmt.Printf("✓ Verified GitHub PR Agent Work Proof offline (verdict=%s, signer=%s)\n  %s\n",
		rep.Verdict, rep.SignerPub, rep.TruthNote)
	return nil
}

func isExistingRegularFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func buildGitHubActionsPRProofWorkflow(strict bool) string {
	verifyFlags := "--allow-missing "
	modeComment := "# Verifies any PR carrying a Nektar Agent Work Proof (human-only PRs without a proof pass)."
	if strict {
		verifyFlags = ""
		modeComment = "# Strict mode: requires every Pull Request to carry a valid signed Nektar Agent Work Proof."
	}
	return fmt.Sprintf(`name: Verify Nektar Agent Work Proof
%s

on:
  pull_request:
    types: [opened, edited, synchronize, reopened]

permissions:
  contents: read
  pull-requests: read

jobs:
  verify-agent-proof:
    runs-on: ubuntu-latest
    steps:
      - name: Install Nektar verifier (single pure-Go binary)
        run: |
          curl -fsSL https://nektar.run/install.sh | sh
          echo "$HOME/.local/bin" >> "$GITHUB_PATH"

      - name: Verify PR Agent Work Proof offline
        env:
          PR_BODY: ${{ github.event.pull_request.body }}
        run: |
          printf '%%s\n' "$PR_BODY" | nektar pr verify %s-
`, modeComment, verifyFlags)
}

func cmdPRInitCI(args []string) error {
	fs := flag.NewFlagSet("pr init-ci", flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), `Usage: nektar pr init-ci [-strict] [-force] [-out .github/workflows/nektar-proof.yml]

Generate a GitHub Actions workflow that cryptographically verifies Nektar Agent Work Proofs
on Pull Requests (zero cloud accounts or secrets required).

Flags:
`)
		fs.PrintDefaults()
	}
	strict := fs.Bool("strict", false, "Require every Pull Request to carry a signed Nektar Agent Work Proof")
	force := fs.Bool("force", false, "Overwrite existing workflow file if present")
	outPath := fs.String("out", filepath.FromSlash(".github/workflows/nektar-proof.yml"), "Output path for GitHub Actions workflow")
	asJSON := fs.Bool("json", false, "Emit machine-readable JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}

	target := filepath.Clean(strings.TrimSpace(*outPath))
	if target == "" || target == "." {
		return errors.New("output workflow path cannot be empty")
	}
	if !*force && isExistingRegularFile(target) {
		return fmt.Errorf("%s already exists (pass -force to overwrite)", target)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
		return err
	}
	yamlBody := buildGitHubActionsPRProofWorkflow(*strict)
	if err := os.WriteFile(target, []byte(yamlBody), 0o600); err != nil {
		return err
	}
	if *asJSON {
		return printJSON(map[string]any{
			"ok":     true,
			"path":   filepath.ToSlash(target),
			"strict": *strict,
		})
	}
	fmt.Printf("✓ Wrote GitHub Actions PR verification workflow to %s (strict=%v)\n", filepath.ToSlash(target), *strict)
	return nil
}
