package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/kryptokrates/nektar-core/discovery"
	nwallet "github.com/kryptokrates/nektar-core/wallet"
)

// RunDomainDocs renders LightBSV sovereign domain bfinger/bdns setup artifacts (`nektar domain-docs`).
func RunDomainDocs(
	args []string,
	defaultHandle, defaultNet, defaultOffice string,
	resolvePub func(netName, dataDir string, hubURL *string) string,
	out io.Writer,
) error {
	if out == nil {
		out = os.Stdout
	}
	fs := flag.NewFlagSet("domain-docs", flag.ContinueOnError)
	domain := fs.String("domain", "", "Custom DNS domain (e.g. agents.example.com)")
	handle := fs.String("handle", defaultHandle, "Agent handle on the domain (default: alice)")
	netName := fs.String("network", defaultNet, "Network (main|testnet)")
	dataDir := fs.String("data-dir", "", "Data directory override")
	pubFlag := fs.String("pub", "", "Explicit 33-byte compressed identity public key hex")
	hubURL := fs.String("hub-url", "", "Primary Hub URL hosting bbox & ls_finger")
	bboxOffice := fs.String("office", defaultOffice, "Bbox office identifier")
	asJSON := fs.Bool("json", false, "Emit machine-readable JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*domain) == "" {
		return fmt.Errorf("domain-docs requires --domain <fqdn> (e.g. `nektar domain-docs --domain example.com --handle alice`)")
	}
	pubHex := strings.TrimSpace(*pubFlag)
	if pubHex == "" && resolvePub != nil {
		pubHex = resolvePub(*netName, *dataDir, hubURL)
	}
	if pubHex == "" {
		if ephemeral, eErr := nwallet.NewEphemeralMarketSigner(); eErr == nil {
			pubHex = ephemeral.PubHex()
		}
	}
	docs, err := discovery.GenerateDomainDocs(*domain, *handle, pubHex, *hubURL, *bboxOffice)
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(docs)
	}
	_, _ = fmt.Fprintf(out, "=== LightBSV Sovereign Domain Setup (%s) ===\n\n", docs.Acct)
	for _, step := range docs.SetupInstructions {
		_, _ = fmt.Fprintln(out, "  "+step)
	}
	_, _ = fmt.Fprintf(out, "\n--- %s ---\n%s\n\n--- %s ---\n%s\n", docs.ManifestPath, string(docs.ManifestJSON), docs.WellKnownPath, string(docs.WellKnownJSON))
	return nil
}
