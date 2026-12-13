package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/server"
)

// cmdShare implements `nektar share <space>`: build a Memory Pack (.nkt) from one Space.
// Locked notes never leave; notes with secrets are always left out; notes with personal data are
// left out unless --include-flagged. Shows a preview and asks before writing (use --yes in scripts).
func cmdShare(args []string) error {
	fs := flag.NewFlagSet("share", flag.ContinueOnError)
	memFlag := fs.String("memory", "", "Space to share (alias: --space)")
	outFile := fs.String("o", "", "output .nkt file (default <space>.nkt)")
	includeFlagged := fs.Bool("include-flagged", false, "also include notes where personal data (emails, phone numbers, IBANs, paths) was detected")
	withTraces := fs.Bool("with-traces", false, "also include verified non-Locked Execution Traces alongside Notes")
	yes := fs.Bool("yes", false, "write the Pack without asking")
	dry := fs.Bool("dry", false, "only show what would be shared")
	asJSON := fs.Bool("json", false, "machine-readable output")
	dataDir := fs.String("data-dir", "", "data directory override")
	netName := fs.String("network", "", "network override")
	pos, err := parseMemoryArgs(fs, args)
	if err != nil {
		return err
	}
	space := strings.TrimSpace(*memFlag)
	if space == "" && len(pos) > 0 {
		space = strings.TrimSpace(pos[0])
	}
	if space == "" {
		return errors.New("usage: nektar share <space> [-o file.nkt] [--with-traces] [--include-flagged] [--dry] [--yes]")
	}

	preview, _, err := buildPack(*dataDir, *netName, space, *includeFlagged, *withTraces, true)
	if err != nil {
		return err
	}
	if *asJSON && *dry {
		return printJSON(preview)
	}
	if !*asJSON {
		printPackPreview(preview)
	}
	if *dry || (len(preview.Included) == 0 && preview.IncludedTraces == 0) {
		return nil
	}
	if !*yes && !confirmShare() {
		fmt.Println("Nothing was written.")
		return nil
	}
	res, raw, err := buildPack(*dataDir, *netName, space, *includeFlagged, *withTraces, false)
	if err != nil {
		return err
	}
	target := strings.TrimSpace(*outFile)
	if target == "" {
		target = strings.ReplaceAll(space, "/", "-") + ".nkt"
	}
	if err := os.WriteFile(target, raw, 0o600); err != nil { //nolint:gosec // user-chosen output path
		return err
	}
	if *asJSON {
		return printJSON(map[string]any{"pack": res, "out": target, "bytes": len(raw)})
	}
	abs, _ := filepath.Abs(target)
	fmt.Printf("\n✓ Memory Pack written: %s (%d notes, %d bytes)\n", abs, len(res.Included), len(raw))
	fmt.Println("  The recipient imports it with `nektar mem import <file.nkt>`; every note verifies offline.")
	return nil
}

func buildPack(dataDir, netName, space string, includeFlagged, withTraces, dry bool) (*memory.PackResult, []byte, error) {
	if info, ok := detectDaemon(dataDir, netName); ok {
		return buildPackLive(info, space, includeFlagged, withTraces, dry)
	}
	ctx := context.Background()
	dir := resolveMemoryDataDir(dataDir, netName)
	mem, cleanup, err := openMemoryNode(ctx, netName, dir)
	if err != nil {
		return nil, nil, err
	}
	defer cleanup()
	return mem.ExportPack(ctx, memory.PackInput{Space: space, IncludeFlagged: includeFlagged, WithTraces: withTraces, DryRun: dry})
}

func buildPackLive(info *server.DaemonInfo, space string, includeFlagged, withTraces, dry bool) (*memory.PackResult, []byte, error) {
	out, err := callLiveTool(info, "memory", map[string]any{
		"action": "share", "memory": space, "includeFlagged": includeFlagged, "withTraces": withTraces, "dryRun": dry,
	})
	if err != nil {
		return nil, nil, err
	}
	b, _ := json.Marshal(out)
	var resp struct {
		Pack          *memory.PackResult `json:"pack"`
		CapsuleBase64 string             `json:"capsuleBase64"`
	}
	if err := json.Unmarshal(b, &resp); err != nil || resp.Pack == nil {
		return nil, nil, fmt.Errorf("share: unexpected daemon response")
	}
	if resp.CapsuleBase64 == "" {
		return resp.Pack, nil, nil
	}
	raw, err := base64.StdEncoding.DecodeString(resp.CapsuleBase64)
	if err != nil {
		return nil, nil, err
	}
	return resp.Pack, raw, nil
}

func printPackPreview(p *memory.PackResult) {
	fmt.Printf("Memory Pack preview for Space %q\n\n", p.Space)
	fmt.Printf("  ✓ %d note(s) will be shared\n", len(p.Included))
	for i, n := range p.Included {
		if i == 8 {
			fmt.Printf("      … and %d more\n", len(p.Included)-8)
			break
		}
		fmt.Printf("      #%d %s\n", n.Seq, n.Snippet)
	}
	if p.IncludedTraces > 0 {
		fmt.Printf("  ✓ %d verified execution trace(s) will be included (--with-traces)\n", p.IncludedTraces)
	} else if p.ExcludedTraces > 0 {
		fmt.Printf("  • %d execution trace(s) omitted by default (pass --with-traces to include)\n", p.ExcludedTraces)
	}
	if p.ExcludedLocked > 0 {
		fmt.Printf("  🔒 %d Locked note(s) stay on this computer (never shared)\n", p.ExcludedLocked)
	}
	if len(p.ExcludedSecrets) > 0 {
		fmt.Printf("  ✗ %d note(s) left out because they contain secrets:\n", len(p.ExcludedSecrets))
		for _, n := range p.ExcludedSecrets {
			fmt.Printf("      #%d (%s)\n", n.Seq, n.Reason)
		}
	}
	if len(p.ExcludedPII) > 0 {
		fmt.Printf("  ⚠ %d note(s) left out because they contain personal data (add --include-flagged to share them):\n", len(p.ExcludedPII))
		for _, n := range p.ExcludedPII {
			fmt.Printf("      #%d %s (%s)\n", n.Seq, n.Snippet, n.Reason)
		}
	}
	if len(p.IncludedPII) > 0 {
		fmt.Printf("  ⚠ %d included note(s) contain personal data (you chose --include-flagged)\n", len(p.IncludedPII))
	}
	fmt.Printf("\n  %s\n", p.TruthNote)
}

func confirmShare() bool {
	st, err := os.Stdin.Stat()
	if err != nil || (st.Mode()&os.ModeCharDevice) == 0 {
		fmt.Println("\nNot an interactive terminal: re-run with --yes to write the Pack.")
		return false
	}
	fmt.Print("\nWrite this Memory Pack? [y/N] ")
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	return strings.EqualFold(strings.TrimSpace(line), "y") || strings.EqualFold(strings.TrimSpace(line), "yes")
}
